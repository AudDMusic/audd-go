package audd

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Source is what callers pass to Recognize / RecognizeEnterprise. Acceptable
// concrete types are:
//
//   - string — an HTTP(S) URL or an existing file path on disk.
//   - []byte — raw bytes; safe to retry.
//   - io.Reader — caller's choice. Must be an io.Seeker if retries are
//     possible; non-seekers will surface a clean error on attempt 2 rather
//     than silently sending an empty body.
//
// (We don't define this as a closed sum type because Go interfaces don't
// constrain that way; runtime type-switches in prepareSource accept the
// supported set and reject everything else.)
type Source any

// reopenerFn yields fresh request fields on each invocation. Used inside the
// retry-wrapped request closure so each attempt sends a fresh body.
type reopenerFn func() (formFields, error)

// prepareSource returns a re-opener for the given source.
//
// Per-attempt re-opening is a defensive pattern: net/http does NOT auto-rewind
// a body reader between attempts, so without this we'd silently send empty
// bodies on retry.
func prepareSource(source Source) (reopenerFn, error) {
	switch s := source.(type) {
	case string:
		return prepareStringSource(s)
	case []byte:
		buf := s
		return func() (formFields, error) {
			return formFields{File: &fileField{
				Name: "upload.bin", ContentType: "application/octet-stream",
				Reader: bytes.NewReader(buf), At: bytes.NewReader(buf), Size: int64(len(buf)),
			}}, nil
		}, nil
	case io.Reader:
		return prepareReaderSource(s)
	case nil:
		return nil, fmt.Errorf("audd: source must not be nil")
	default:
		return nil, fmt.Errorf("audd: unsupported source type %T; pass a URL string, a file path string, an io.Reader, or []byte", source)
	}
}

// prepareStringSource handles the URL / file-path / typo'd-input cases.
func prepareStringSource(s string) (reopenerFn, error) {
	if strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://") {
		urlStr := s
		return func() (formFields, error) {
			return formFields{Data: map[string]string{"url": urlStr}}, nil
		}, nil
	}
	// File path?
	if info, err := os.Stat(s); err == nil && !info.IsDir() {
		path := s
		return func() (formFields, error) {
			f, err := os.Open(path) // nolint:gosec // user-supplied path is intentional
			if err != nil {
				return formFields{}, err
			}
			file := &fileField{
				Name: filepath.Base(path), ContentType: "application/octet-stream",
				Reader: f,
			}
			// The size of a pipe or a device isn't known before it's read, and
			// some file systems say that it's 0.
			if info, err := f.Stat(); err == nil && info.Mode().IsRegular() && info.Size() > 0 {
				file.At, file.Size = f, info.Size()
			}
			return formFields{File: file}, nil
		}, nil
	}
	// Better message for typo'd URLs. Tell them what we were looking for
	// instead of just "file not found".
	return nil, fmt.Errorf("audd: %q is not an HTTP URL (must start with http:// or https://) and is not an existing file path; pass a URL string, a file path string, an io.Reader, or []byte", s)
}

// prepareReaderSource handles io.Reader sources, with a one-shot guard that
// fails clearly if a non-seeker is retried.
//
// The reader stays owned by the caller: it is wrapped in a plain io.Reader
// shell so the transport's close-after-attempt (which releases SDK-opened
// files) never closes caller-supplied resources.
func prepareReaderSource(r io.Reader) (reopenerFn, error) {
	seeker, isSeeker := r.(io.Seeker)
	var startPos int64
	if isSeeker {
		pos, err := seeker.Seek(0, io.SeekCurrent)
		if err != nil {
			isSeeker = false
		} else {
			startPos = pos
		}
	}
	first := true
	return func() (formFields, error) {
		if first {
			first = false
		} else {
			if !isSeeker {
				return formFields{}, errors.New("audd: cannot retry an unseekable io.Reader; pass []byte (buffer the content yourself) or a file path / URL instead")
			}
			if _, err := seeker.Seek(startPos, io.SeekStart); err != nil {
				return formFields{}, err
			}
		}
		file := &fileField{
			Name: "upload.bin", ContentType: "application/octet-stream",
			Reader: callerOwnedReader{r},
		}
		if at := readerAt(r); at != nil && isSeeker {
			end, endErr := seeker.Seek(0, io.SeekEnd)
			if _, err := seeker.Seek(startPos, io.SeekStart); err != nil {
				return formFields{}, err
			}
			// Some devices can't say where they end, or say that they end where
			// they start, but they can be read.
			if endErr == nil && end > startPos {
				file.At, file.Size = io.NewSectionReader(at, startPos, end-startPos), end-startPos
			}
		}
		return formFields{File: file}, nil
	}, nil
}

// readerAt returns r as an io.ReaderAt if its ReadAt surely gives the same
// bytes as its Read. A type that embeds *os.File has both, but its Read can be
// another one, for example to show the progress of an upload.
func readerAt(r io.Reader) io.ReaderAt {
	switch s := r.(type) {
	case *os.File:
		return s
	case *bytes.Reader:
		return s
	case *strings.Reader:
		return s
	case *io.SectionReader:
		return s
	}
	return nil
}

// callerOwnedReader hides any Close method on a caller-supplied reader so the
// transport never closes resources it doesn't own.
type callerOwnedReader struct {
	io.Reader
}
