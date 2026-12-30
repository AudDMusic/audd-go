package audd

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCustomCatalog_Add_Success(t *testing.T) {
	var seenAudioID string
	var seenFile bool
	c, _ := newMockClient(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/upload/", r.URL.Path)
		require.NoError(t, r.ParseMultipartForm(1<<20))
		seenAudioID = r.FormValue("audio_id")
		_, _, err := r.FormFile("file")
		seenFile = err == nil
		_, _ = w.Write([]byte(`{"status":"success","result":true}`))
	})
	defer func() { _ = c.Close() }()

	err := c.CustomCatalog().Add(42, []byte("song-bytes"))
	require.NoError(t, err)
	assert.Equal(t, "42", seenAudioID)
	assert.True(t, seenFile, "must upload a file part")
}

func TestCustomCatalog_Add_AccessError_Override(t *testing.T) {
	c, _ := newMockClient(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"status":"error","error":{"error_code":904,"error_message":"no access"}}`))
	})
	defer func() { _ = c.Close() }()

	err := c.CustomCatalog().Add(1, []byte("x"))
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrCustomCatalogAccess)
	assert.ErrorIs(t, err, ErrSubscription)

	var ccErr *AudDCustomCatalogAccessError
	require.True(t, errors.As(err, &ccErr))
	assert.Contains(t, err.Error(), "custom catalog")
	assert.Contains(t, err.Error(), "api@audd.io")
	assert.Contains(t, err.Error(), "no access")
}

func TestCustomCatalog_Add_OtherErrorIsNotOverridden(t *testing.T) {
	c, _ := newMockClient(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"status":"error","error":{"error_code":900,"error_message":"bad token"}}`))
	})
	defer func() { _ = c.Close() }()
	err := c.CustomCatalog().Add(1, []byte("x"))
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrAuthentication)
	var ccErr *AudDCustomCatalogAccessError
	assert.False(t, errors.As(err, &ccErr))
}

func TestCustomCatalog_Add_ReaderSource(t *testing.T) {
	c, _ := newMockClient(t, func(w http.ResponseWriter, r *http.Request) {
		require.NoError(t, r.ParseMultipartForm(1<<20))
		f, _, err := r.FormFile("file")
		require.NoError(t, err)
		defer func() { _ = f.Close() }()
		_, _ = w.Write([]byte(`{"status":"success"}`))
	})
	defer func() { _ = c.Close() }()
	require.NoError(t, c.CustomCatalog().Add(7, strings.NewReader("buf")))
}

// newCustomCatalogClientWithBigRetry builds a client whose user-configured
// MaxAttempts is 5 — enough to prove that CustomCatalog.Add overrides the
// global setting and pins to a single attempt: an upload is never retried
// automatically.
func newCustomCatalogClientWithBigRetry(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c := NewClient("test", WithHTTPClient(srv.Client()), WithMaxAttempts(5))
	c.standardHTTP = newHTTPClient("test", 0, srv.Client())
	c.enterpriseHTTP = newHTTPClient("test", 0, srv.Client())
	c.longpollHTTP = newHTTPClient("test-token", 0, &http.Client{Transport: rewriteTransport{base: srv.URL}})
	c.standardHTTP.apiToken = "test-token"
	c.enterpriseHTTP.apiToken = "test-token"
	c.standardHTTP.hc = &http.Client{Transport: rewriteTransport{base: srv.URL}}
	c.enterpriseHTTP.hc = &http.Client{Transport: rewriteTransport{base: srv.URL}}
	return c
}

func TestCustomCatalog_Add_DoesNotRetryOn5xx(t *testing.T) {
	var calls int32
	c := newCustomCatalogClientWithBigRetry(t, func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(`{"status":"error"}`))
	})
	defer func() { _ = c.Close() }()

	err := c.CustomCatalog().Add(1, []byte("audio"))
	require.Error(t, err, "5xx must surface as an error")
	assert.Equal(t, int32(1), atomic.LoadInt32(&calls), "upload must not be retried automatically on 5xx")
}

func TestCustomCatalog_AddContext_DoesNotRetryOn5xx(t *testing.T) {
	var calls int32
	c := newCustomCatalogClientWithBigRetry(t, func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"status":"error"}`))
	})
	defer func() { _ = c.Close() }()

	err := c.CustomCatalog().AddContext(context.Background(), 1, []byte("audio"))
	require.Error(t, err)
	assert.Equal(t, int32(1), atomic.LoadInt32(&calls), "upload must not be retried automatically on 5xx")
}

// dialErrorTransport returns a pre-upload connect error on every RoundTrip,
// without ever sending bytes. Pre-upload connect errors are the one class
// that mutating endpoints normally retry — but a custom-catalog upload is
// never retried automatically: the caller checks the error before sending
// it again.
type dialErrorTransport struct {
	calls *int32
}

func (d dialErrorTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	atomic.AddInt32(d.calls, 1)
	return nil, &net.OpError{Op: "dial", Err: errors.New("connection refused")}
}

func TestCustomCatalog_Add_DoesNotRetryOnPreUploadConnectError(t *testing.T) {
	var calls int32
	c := NewClient("test", WithMaxAttempts(5))
	t.Cleanup(func() { _ = c.Close() })
	c.longpollHTTP.hc = &http.Client{Transport: dialErrorTransport{calls: &calls}}

	err := c.CustomCatalog().Add(1, []byte("audio"))
	require.Error(t, err)
	var connErr *AudDConnectionError
	require.True(t, errors.As(err, &connErr), "transport failure must be wrapped as AudDConnectionError")
	assert.Equal(t, int32(1), atomic.LoadInt32(&calls), "upload must not be retried automatically on transport failure")
}

func TestCustomCatalog_AddContext_DoesNotRetryOnPreUploadConnectError(t *testing.T) {
	var calls int32
	c := NewClient("test", WithMaxAttempts(5))
	t.Cleanup(func() { _ = c.Close() })
	c.longpollHTTP.hc = &http.Client{Transport: dialErrorTransport{calls: &calls}}

	err := c.CustomCatalog().AddContext(context.Background(), 1, []byte("audio"))
	require.Error(t, err)
	assert.Equal(t, int32(1), atomic.LoadInt32(&calls), "upload must not be retried automatically on transport failure")
}

// catalogCalls are the calls to the catalog, with and without a context.
func catalogCalls(ctx context.Context, cc *CustomCatalogClient) map[string]func() error {
	return map[string]func() error{
		"Add":           func() error { return cc.Add(7, []byte("audio")) },
		"AddContext":    func() error { return cc.AddContext(ctx, 7, []byte("audio")) },
		"List":          func() error { _, err := cc.List(); return err },
		"ListContext":   func() error { _, err := cc.ListContext(ctx); return err },
		"Delete":        func() error { return cc.Delete(7) },
		"DeleteContext": func() error { return cc.DeleteContext(ctx, 7) },
	}
}

func answerCatalog(w http.ResponseWriter, r *http.Request) {
	result := "null"
	if r.URL.Path == "/list/" {
		result = `[{"audio_id": 7, "duration_ms": 238034, "added": "2026-12-30"}, {"audio_id": 5000000000, "duration_ms": 215102}]`
	}
	_, _ = w.Write([]byte(`{"status": "success", "result": ` + result + `}`))
}

func TestCustomCatalog_List(t *testing.T) {
	c, _ := newMockClient(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/list/", r.URL.Path)
		require.NoError(t, r.ParseMultipartForm(1<<20))
		assert.Equal(t, map[string][]string{"api_token": {"test-token"}}, map[string][]string(r.MultipartForm.Value))
		answerCatalog(w, r)
	})
	defer func() { _ = c.Close() }()
	songs, err := c.CustomCatalog().List()
	require.NoError(t, err)
	require.Len(t, songs, 2)
	assert.Equal(t, []int{7, 238034, 5000000000, 215102}, []int{songs[0].AudioID, songs[0].DurationMs, songs[1].AudioID, songs[1].DurationMs})
	assert.JSONEq(t, `"2026-12-30"`, string(songs[0].Extras["added"]))
	assert.Empty(t, songs[1].Extras)
	assert.JSONEq(t, `{"audio_id": 5000000000, "duration_ms": 215102}`, string(songs[1].RawResponse))
}

func TestCustomCatalog_List_NeverFailsOverAnOddResult(t *testing.T) {
	for result, want := range map[string][][2]int{
		`[]`: {}, `null`: {}, `"nothing"`: {},
		`[{"audio_id": "7", "duration_ms": "238034"}, "?", null, {"audio_id": 8, "duration_ms": null}]`: {{7, 238034}, {8, 0}},
	} {
		c, _ := newMockClient(t, func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"status": "success", "result": ` + result + `}`))
		})
		songs, err := c.CustomCatalog().List()
		require.NoError(t, err, result)
		found := [][2]int{}
		for _, s := range songs {
			found = append(found, [2]int{s.AudioID, s.DurationMs})
		}
		assert.Equal(t, want, found, result)
		_ = c.Close()
	}
}

// With all=true, a custom catalog returns a list: the first match counts.
func TestCustomCatalog_RecognizeTakesTheFirstOfSeveralMatches(t *testing.T) {
	for result, want := range map[string]int{
		`[{"score": 100, "timecode": "01:03", "audio_id": 51885}, {"score": 90, "audio_id": 7}]`: 51885,
		`[]`: 0, `["?"]`: 0, `[null]`: 0,
	} {
		c, _ := newMockClient(t, func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"status": "success", "result": ` + result + `}`))
		})
		found, err := c.Recognize("https://x.mp3", &RecognizeOptions{ExtraParameters: map[string]string{"all": "true"}})
		require.NoError(t, err, result)
		if want == 0 {
			assert.Nil(t, found, result)
		} else if assert.NotNil(t, found, result) && assert.NotNil(t, found.AudioID, result) {
			assert.Equal(t, want, *found.AudioID, result)
		}
		_ = c.Close()
	}
}

func TestCustomCatalog_Delete(t *testing.T) {
	c, _ := newMockClient(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/delete/", r.URL.Path)
		require.NoError(t, r.ParseMultipartForm(1<<20))
		assert.Equal(t, map[string][]string{"api_token": {"test-token"}, "audio_id": {"5000000000"}}, map[string][]string(r.MultipartForm.Value))
		answerCatalog(w, r)
	})
	defer func() { _ = c.Close() }()
	require.NoError(t, c.CustomCatalog().Delete(5000000000))
}

func TestCustomCatalog_WhatIsSentAgain(t *testing.T) {
	want := map[string][2]int{"Add": {1, 1}, "List": {3, 3}, "Delete": {1, 3}} // after a 502, and without a connection
	for name, requests := range want {
		var calls int32
		c, _ := newMockClient(t, func(w http.ResponseWriter, r *http.Request) {
			atomic.AddInt32(&calls, 1)
			w.WriteHeader(http.StatusBadGateway)
		})
		c.maxAttempts, c.backoffFactor = 3, time.Microsecond
		call := catalogCalls(context.Background(), c.CustomCatalog())[name]
		assert.ErrorIs(t, call(), ErrServer, name)
		assert.Equal(t, requests[0], int(calls), "%s after a 502", name)

		calls = 0
		c.longpollHTTP.hc.Transport = dialErrorTransport{calls: &calls}
		assert.ErrorIs(t, call(), ErrConnection, name)
		assert.Equal(t, requests[1], int(calls), "%s without a connection", name)
		_ = c.Close()
	}
}

func TestCustomCatalog_NoAccess(t *testing.T) {
	c, _ := newMockClient(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"status": "error", "error": {"error_code": 905, "error_message": "the method isn't available for your account."}}`))
	})
	defer func() { _ = c.Close() }()
	for name, call := range catalogCalls(context.Background(), c.CustomCatalog()) {
		err := call()
		assert.ErrorIs(t, err, ErrCustomCatalogAccess, name)
		assert.ErrorContains(t, err, "api@audd.io", name)
	}
}

func TestCustomCatalog_Add_FileIsTooLarge(t *testing.T) {
	c, _ := newMockClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		_, _ = w.Write([]byte("<html>413 Request Entity Too Large</html>"))
	})
	defer func() { _ = c.Close() }()
	err := c.CustomCatalog().Add(1, []byte("audio"))
	assert.ErrorIs(t, err, ErrInvalidAudio)
	assert.ErrorContains(t, err, "too large")
	assert.ErrorContains(t, err, "URL")
	var apiErr *AudDAPIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, http.StatusRequestEntityTooLarge, apiErr.HTTPStatus)
}

func TestCustomCatalog_WaitsLongerThanTheServer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(20 * time.Millisecond)
		answerCatalog(w, r)
	}))
	t.Cleanup(srv.Close)
	for _, tc := range []struct{ standard, upload, others time.Duration }{
		{5 * time.Millisecond, 5 * time.Minute, 90 * time.Second}, // too short for these calls
		{2 * time.Minute, 5 * time.Minute, 2 * time.Minute},       // a longer one counts here, too
		{0, 0, 0}, // no limit at all
	} {
		for _, injected := range []bool{false, true} {
			transport := &limitTransport{rewriteTransport: rewriteTransport{base: srv.URL}}
			opts := []Option{WithStandardTimeout(tc.standard), WithMaxAttempts(1)}
			if injected {
				opts = append(opts, WithHTTPClient(&http.Client{Transport: transport}))
			}
			c := NewClient("t", opts...)
			for _, h := range []*httpClient{c.standardHTTP, c.longpollHTTP} {
				h.hc.Transport = transport
			}
			for name, call := range catalogCalls(context.Background(), c.CustomCatalog()) {
				transport.limits = nil
				require.NoError(t, call(), "%s, standard timeout %s", name, tc.standard)
				want := tc.others
				if strings.HasPrefix(name, "Add") {
					want = tc.upload
				}
				assert.Equal(t, []time.Duration{want}, transport.limits, "%s, standard timeout %s", name, tc.standard)
			}
			_ = c.Close()
		}
	}
}

func TestCustomCatalog_UsesTheContext(t *testing.T) {
	c, _ := newMockClient(t, answerCatalog)
	defer func() { _ = c.Close() }()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for name, call := range catalogCalls(ctx, c.CustomCatalog()) {
		if err := call(); strings.HasSuffix(name, "Context") {
			assert.ErrorIs(t, err, context.Canceled, name)
			assert.ErrorIs(t, err, ErrConnection, name)
		} else {
			assert.NoError(t, err, name)
		}
	}
}

func TestCustomCatalog_EmitsEvents(t *testing.T) {
	var events []string
	c, _ := newMockClient(t, answerCatalog)
	defer func() { _ = c.Close() }()
	c.onEvent = func(e AudDEvent) { events = append(events, e.Kind+" "+e.Method+" "+e.URL) }
	calls := catalogCalls(context.Background(), c.CustomCatalog())
	for name, method := range map[string]string{"Add": "upload", "List": "list", "Delete": "delete"} {
		events = nil
		require.NoError(t, calls[name]())
		url := "https://api.audd.io/" + method + "/"
		assert.Equal(t, []string{"request " + method + " " + url, "response " + method + " " + url}, events, name)
	}
}
