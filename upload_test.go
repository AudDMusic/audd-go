package audd

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// upload is what the server of these tests received in one request.
type upload struct {
	path, token, filename string
	length                int64
	chunked               bool
	size                  int64
	sum                   [sha256.Size]byte
}

// uploadServer reads every upload completely and answers with the given
// status codes, one after the other, then with 200. At "/first", it redirects.
func uploadServer(t *testing.T, statuses ...int) (*Client, *[]upload) {
	t.Helper()
	got := &[]upload{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u := upload{path: r.URL.Path, length: r.ContentLength, chunked: len(r.TransferEncoding) > 0}
		mr, err := r.MultipartReader()
		if err != nil {
			t.Errorf("not a multipart request: %v", err)
			return
		}
		for {
			part, err := mr.NextPart()
			if err != nil {
				if !errors.Is(err, io.EOF) {
					t.Errorf("the upload is broken: %v", err)
				}
				break
			}
			if part.FormName() == "api_token" {
				b, _ := io.ReadAll(part)
				u.token = string(b)
			}
			if part.FormName() == "file" {
				u.filename = part.FileName()
				hash := sha256.New()
				u.size, _ = io.Copy(hash, part)
				copy(u.sum[:], hash.Sum(nil))
			}
		}
		*got = append(*got, u)
		if n := len(*got); n <= len(statuses) {
			if statuses[n-1] == http.StatusTemporaryRedirect {
				w.Header().Set("Location", "/second")
			}
			w.WriteHeader(statuses[n-1])
			return
		}
		_, _ = w.Write([]byte(`{"status":"success","result":[]}`))
	}))
	t.Cleanup(srv.Close)
	c := NewClient("test", WithBackoffFactor(time.Millisecond))
	c.enterpriseHTTP = newHTTPClient("test", 0, &http.Client{Transport: toServer{srv.Listener.Addr().String()}})
	t.Cleanup(func() { _ = c.Close() })
	return c, got
}

// toServer sends the SDK's request unchanged, but to the test server.
type toServer struct{ host string }

func (s toServer) RoundTrip(req *http.Request) (*http.Response, error) {
	out := req.Clone(req.Context())
	out.URL.Scheme, out.URL.Host = "http", s.host
	return http.DefaultTransport.RoundTrip(out)
}

// sparseFile makes a large file that takes almost no space on the disk.
func sparseFile(t *testing.T, size int64) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "show.wav")
	f, err := os.Create(path)
	require.NoError(t, err)
	_, err = f.WriteString("RIFF")
	require.NoError(t, err)
	require.NoError(t, f.Truncate(size))
	require.NoError(t, f.Close())
	return path
}

func openFile(t *testing.T, path string) *os.File {
	t.Helper()
	f, err := os.Open(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = f.Close() })
	return f
}

// onlySeeker is a reader that can be sent again, but not read at any position.
type onlySeeker struct{ io.ReadSeeker }

func TestUpload_LongRecordingIsNotKeptInMemory(t *testing.T) {
	const size = 300_000_000
	path := sparseFile(t, size)
	data := make([]byte, size)
	for name, source := range map[string]Source{
		"path":    path,
		"os.File": openFile(t, path),
		"bytes":   data,
	} {
		t.Run(name, func(t *testing.T) {
			c, got := uploadServer(t)
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			_, err := c.RecognizeEnterprise(source, nil)
			runtime.ReadMemStats(&after)
			require.NoError(t, err)
			require.Len(t, *got, 1)
			assert.EqualValues(t, size, (*got)[0].size)
			assert.Less(t, after.TotalAlloc-before.TotalAlloc, uint64(size/10), "allocated for one upload")
		})
	}
}

func TestUpload_ArrivesWholeWithItsLength(t *testing.T) {
	content := bytes.Repeat([]byte("0123456789abcdef"), 40_000)
	path := filepath.Join(t.TempDir(), "my \"clip\" ä.mp3")
	require.NoError(t, os.WriteFile(path, content, 0o600))
	for name, tc := range map[string]struct {
		source   Source
		filename string
	}{
		"path":                  {path, "my \"clip\" ä.mp3"},
		"os.File":               {openFile(t, path), "upload.bin"},
		"bytes":                 {content, "upload.bin"},
		"bytes.Reader":          {bytes.NewReader(content), "upload.bin"},
		"strings.Reader":        {strings.NewReader(string(content)), "upload.bin"},
		"seeker, no ReaderAt":   {onlySeeker{bytes.NewReader(content)}, "upload.bin"},
		"neither (like a pipe)": {io.MultiReader(bytes.NewReader(content)), "upload.bin"},
	} {
		t.Run(name, func(t *testing.T) {
			c, got := uploadServer(t)
			_, err := c.RecognizeEnterprise(tc.source, nil)
			require.NoError(t, err)
			require.Len(t, *got, 1)
			u := (*got)[0]
			assert.Equal(t, "test", u.token)
			assert.Equal(t, tc.filename, u.filename)
			assert.EqualValues(t, len(content), u.size)
			assert.Equal(t, sha256.Sum256(content), u.sum)
			assert.False(t, u.chunked)
			assert.Greater(t, u.length, int64(len(content)))
		})
	}
}

func TestUpload_EmptyFileIsSentEmpty(t *testing.T) {
	c, got := uploadServer(t)
	path := filepath.Join(t.TempDir(), "empty.mp3")
	require.NoError(t, os.WriteFile(path, nil, 0o600))
	for _, source := range []Source{path, []byte{}, strings.NewReader("")} {
		_, err := c.RecognizeEnterprise(source, nil)
		require.NoError(t, err)
	}
	require.Len(t, *got, 3)
	for _, u := range *got {
		assert.Zero(t, u.size)
		assert.False(t, u.chunked)
	}
}

// Some file systems don't know a file's size before it has been read, and say
// that it's 0.
func TestUpload_AFileThatSaysItIsEmptyIsReadToItsEnd(t *testing.T) {
	const path = "/proc/version"
	content, err := os.ReadFile(path)
	if err != nil {
		t.Skip("only on Linux")
	}
	for _, source := range []Source{path, openFile(t, path)} {
		c, got := uploadServer(t)
		_, err := c.RecognizeEnterprise(source, nil)
		require.NoError(t, err)
		require.Len(t, *got, 1)
		assert.EqualValues(t, len(content), (*got)[0].size)
		assert.Equal(t, sha256.Sum256(content), (*got)[0].sum)
	}
}

func TestUpload_StartsWhereTheReaderStands_AlsoWhenItIsRepeated(t *testing.T) {
	path := filepath.Join(t.TempDir(), "clip.mp3")
	require.NoError(t, os.WriteFile(path, []byte("0123456789"), 0o600))
	for name, make := range map[string]func() io.ReadSeeker{
		"os.File":             func() io.ReadSeeker { return openFile(t, path) },
		"seeker, no ReaderAt": func() io.ReadSeeker { return onlySeeker{strings.NewReader("0123456789")} },
	} {
		t.Run(name, func(t *testing.T) {
			source := make()
			_, err := source.Seek(4, io.SeekStart)
			require.NoError(t, err)
			c, got := uploadServer(t, 503, 502)
			_, err = c.RecognizeEnterprise(source, nil)
			require.NoError(t, err)
			require.Len(t, *got, 3)
			for _, u := range *got {
				assert.Equal(t, sha256.Sum256([]byte("456789")), u.sum)
			}
		})
	}
}

func TestUpload_IsWholeAgainAfterARedirect(t *testing.T) {
	content := bytes.Repeat([]byte("abc"), 100_000)
	path := filepath.Join(t.TempDir(), "clip.mp3")
	require.NoError(t, os.WriteFile(path, content, 0o600))
	for _, source := range []Source{path, content, openFile(t, path)} {
		c, got := uploadServer(t, http.StatusTemporaryRedirect)
		_, err := c.RecognizeEnterprise(source, nil)
		require.NoError(t, err)
		require.Len(t, *got, 2)
		assert.Equal(t, "/second", (*got)[1].path)
		assert.Equal(t, (*got)[0].sum, (*got)[1].sum)
		assert.Equal(t, sha256.Sum256(content), (*got)[1].sum)
	}
}

// keepingTransport answers without reading the request, and keeps it.
type keepingTransport struct{ req *http.Request }

func (k *keepingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	k.req = req
	return &http.Response{
		StatusCode: http.StatusOK, Header: http.Header{}, Request: req,
		Body: io.NopCloser(strings.NewReader(`{"status":"success","result":[]}`)),
	}, nil
}

func TestUpload_SourceIsNotReadAnymoreAfterTheCall(t *testing.T) {
	transport := &keepingTransport{}
	c := NewClient("test")
	c.enterpriseHTTP = newHTTPClient("test", 0, &http.Client{Transport: transport})
	defer func() { _ = c.Close() }()
	data := make([]byte, 200_000)
	for _, source := range []Source{data, bytes.NewReader(data)} {
		copy(data, make([]byte, len(data)))
		_, err := c.RecognizeEnterprise(source, nil)
		require.NoError(t, err)
		copy(data, bytes.Repeat([]byte("the next recording"), 10_000))
		// net/http may read the body for a moment longer; the caller's bytes are its own again.
		late, _ := io.ReadAll(transport.req.Body)
		assert.NotContains(t, string(late), "the next recording")
		require.NotNil(t, transport.req.GetBody, "net/http needs it to send the request again on a new connection")
		again, err := transport.req.GetBody()
		require.NoError(t, err)
		late, _ = io.ReadAll(again)
		assert.NotContains(t, string(late), "the next recording")
	}
}

// failing gives an error after its first 100,000 bytes.
type failing struct{ err error }

func (f failing) ReadAt(p []byte, off int64) (int, error) {
	if off >= 100_000 {
		return 0, f.err
	}
	return min(len(p), 100_000), nil
}

// progressFile shows how much was read, like the progress bars that people
// write for uploads. It also has the ReadAt of the file.
type progressFile struct {
	*os.File
	read *int64
}

func (p progressFile) Read(b []byte) (int, error) {
	n, err := p.File.Read(b)
	*p.read += int64(n)
	return n, err
}

func TestUpload_ATypeWithItsOwnReadIsReadWithIt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "clip.mp3")
	require.NoError(t, os.WriteFile(path, make([]byte, 100_000), 0o600))
	var read int64
	c, got := uploadServer(t)
	_, err := c.RecognizeEnterprise(progressFile{openFile(t, path), &read}, nil)
	require.NoError(t, err)
	assert.EqualValues(t, 100_000, read)
	require.Len(t, *got, 1)
	assert.EqualValues(t, 100_000, (*got)[0].size)
}

func TestUpload_OverHTTP2(t *testing.T) {
	content := bytes.Repeat([]byte("0123456789abcdef"), 200_000)
	path := filepath.Join(t.TempDir(), "clip.mp3")
	require.NoError(t, os.WriteFile(path, content, 0o600))
	var proto string
	var length int64
	var sum [sha256.Size]byte
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proto, length = r.Proto, r.ContentLength
		file, _, err := r.FormFile("file")
		if err != nil {
			t.Errorf("no file: %v", err)
			return
		}
		hash := sha256.New()
		_, _ = io.Copy(hash, file)
		copy(sum[:], hash.Sum(nil))
		_, _ = w.Write([]byte(`{"status":"success","result":[]}`))
	}))
	srv.EnableHTTP2 = true
	srv.StartTLS()
	defer srv.Close()
	h := newHTTPClient("test", 0, srv.Client())
	reopen, err := prepareSource(path)
	require.NoError(t, err)
	fields, err := reopen()
	require.NoError(t, err)
	_, err = h.postForm(context.Background(), srv.URL, fields)
	require.NoError(t, err)
	assert.Equal(t, "HTTP/2.0", proto)
	assert.Greater(t, length, int64(len(content)))
	assert.Equal(t, sha256.Sum256(content), sum)
}

func TestUpload_AnErrorOfTheSourceIsReportedAndNothingIsRepeated(t *testing.T) {
	broken := errors.New("the disk is broken")
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		_, _ = io.Copy(io.Discard, r.Body)
	}))
	defer srv.Close()
	c := NewClient("test", WithBackoffFactor(time.Millisecond))
	c.enterpriseHTTP = newHTTPClient("test", 0, &http.Client{Transport: toServer{srv.Listener.Addr().String()}})
	defer func() { _ = c.Close() }()
	_, err := retryDo(context.Background(), c.retryPolicy(RetryClassRecognition), func() (*httpResponse, error) {
		return c.enterpriseHTTP.postForm(context.Background(), enterpriseBase, formFields{
			File: &fileField{Name: "a.mp3", At: failing{broken}, Size: 1_000_000},
		})
	})
	require.ErrorIs(t, err, broken)
	assert.LessOrEqual(t, requests.Load(), int32(1))
	_, err = c.RecognizeEnterprise(io.MultiReader(strings.NewReader("start"), iotest.ErrReader(broken)), nil)
	require.ErrorIs(t, err, broken)
	assert.LessOrEqual(t, requests.Load(), int32(1))
}

func TestUpload_AFileThatGetsShorterIsAnError(t *testing.T) {
	path := sparseFile(t, 50_000_000)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadFull(r.Body, make([]byte, 1000))
		_ = os.Truncate(path, 1000)
		_, _ = io.Copy(io.Discard, r.Body)
	}))
	defer srv.Close()
	c := NewClient("test", WithBackoffFactor(time.Millisecond))
	c.enterpriseHTTP = newHTTPClient("test", 0, &http.Client{Transport: toServer{srv.Listener.Addr().String()}})
	defer func() { _ = c.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	_, err := c.RecognizeEnterpriseContext(ctx, path, nil)
	require.Error(t, err)
	assert.NotErrorIs(t, err, context.DeadlineExceeded)
}
