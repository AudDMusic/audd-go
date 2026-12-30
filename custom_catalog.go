package audd

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"time"
)

const (
	// The API can take a minute to answer.
	catalogTimeout = 90 * time.Second
	// For an upload, the time also includes sending the file.
	uploadTimeout = 5 * time.Minute
)

// CustomCatalogClient manages the songs in your private fingerprint catalog.
//
// **This is NOT how you submit audio for music recognition.** For
// recognition, use Client.Recognize (or Client.RecognizeEnterprise to scan
// beyond the first 12 seconds of a file). This client manipulates your **private
// fingerprint catalog** so AudD's recognition can later identify *your own*
// tracks for *your account only*. Requires special access — contact
// api@audd.io if you need it enabled. With this access, Client.Recognize
// searches your catalog instead of our music database.
type CustomCatalogClient struct {
	c *Client
}

func newCustomCatalogClient(c *Client) *CustomCatalogClient {
	return &CustomCatalogClient{c: c}
}

// Add is the no-context convenience wrapper around AddContext. Defaults to
// context.Background().
//
// **Reminder: this is NOT for music recognition.** For recognition, use
// Client.Recognize / Client.RecognizeEnterprise.
func (cc *CustomCatalogClient) Add(audioID int, source Source) error {
	return cc.AddContext(context.Background(), audioID, source)
}

// AddContext fingerprints `source` and stores it under the given audio_id
// slot. Calling again with the same audio_id replaces the song. Track
// audio_id ↔ song mappings on your side: List returns the IDs that are in the
// catalog, and Delete removes a song.
//
// The upload is sent once and never retried automatically: check the error
// before sending it again (an upload to an audio_id that already holds a
// song replaces it).
//
// The formats and the limits: https://docs.audd.io/upload_audio_endpoint
//
// **Reminder: this is NOT for music recognition.** For recognition, use
// Client.Recognize / Client.RecognizeEnterprise.
func (cc *CustomCatalogClient) AddContext(ctx context.Context, audioID int, source Source) error {
	reopen, err := prepareSource(source)
	if err != nil {
		return err
	}
	// A custom-catalog upload is sent once and never retried automatically,
	// whatever the client's MaxAttempts: a failure surfaces to the caller as
	// an error, and the caller decides whether to send it again.
	policy := RetryPolicy{Class: RetryClassMutating, MaxAttempts: 1, BackoffFactor: time.Millisecond}
	_, err = cc.post(ctx, "upload", policy, uploadTimeout, func() (formFields, error) {
		fields, err := reopen()
		if err != nil {
			return formFields{}, err
		}
		if fields.Data == nil {
			fields.Data = map[string]string{}
		}
		fields.Data["audio_id"] = strconv.Itoa(audioID)
		return fields, nil
	})
	return err
}

// List is the no-context convenience wrapper around ListContext. Defaults to
// context.Background().
func (cc *CustomCatalogClient) List() ([]CatalogSong, error) {
	return cc.ListContext(context.Background())
}

// ListContext returns all the songs in your catalog, sorted by their audio_id.
// A song that's still being added isn't in the list yet.
func (cc *CustomCatalogClient) ListContext(ctx context.Context) ([]CatalogSong, error) {
	result, err := cc.post(ctx, "list", cc.c.retryPolicy(RetryClassRead), catalogTimeout, func() (formFields, error) {
		return formFields{}, nil
	})
	if err != nil {
		return nil, err
	}
	return decodeLenientList[CatalogSong](result), nil
}

// Delete is the no-context convenience wrapper around DeleteContext. Defaults
// to context.Background().
func (cc *CustomCatalogClient) Delete(audioID int) error {
	return cc.DeleteContext(context.Background(), audioID)
}

// DeleteContext removes a song from your catalog. It isn't recognized anymore
// after that. If there's no song with this audio_id, that isn't an error.
func (cc *CustomCatalogClient) DeleteContext(ctx context.Context, audioID int) error {
	_, err := cc.post(ctx, "delete", cc.c.retryPolicy(RetryClassMutating), catalogTimeout, func() (formFields, error) {
		return formFields{Data: map[string]string{"audio_id": strconv.Itoa(audioID)}}, nil
	})
	return err
}

// post sends a call to the catalog and returns its result. limit is the time
// for each attempt, but WithStandardTimeout can make it longer.
func (cc *CustomCatalogClient) post(
	ctx context.Context, method string, policy RetryPolicy, limit time.Duration, fields func() (formFields, error),
) (any, error) {
	limit = cc.c.attemptLimit(limit)
	endpoint := apiBase + "/" + method + "/"
	obs := cc.c.observeCall(method, endpoint)
	resp, err := retryDo(ctx, policy, func() (*httpResponse, error) {
		f, err := fields()
		if err != nil {
			return nil, err
		}
		ctx, cancel := applyCallTimeout(ctx, limit)
		defer cancel()
		return cc.c.longpollHTTP.postForm(ctx, endpoint, f)
	})
	if err != nil {
		obs.fail()
		return nil, &AudDConnectionError{Cause: err}
	}
	obs.done(resp)
	if resp.JSONBody == nil {
		if resp.HTTPStatus >= httpClientErrorFloor {
			apiErr := &AudDAPIError{
				ErrorCode:   0,
				Message:     fmt.Sprintf("HTTP %d with non-JSON response body", resp.HTTPStatus),
				HTTPStatus:  resp.HTTPStatus,
				RequestID:   resp.RequestID,
				RawResponse: string(resp.RawBody),
			}
			if resp.HTTPStatus == http.StatusRequestEntityTooLarge {
				apiErr.Message = "HTTP 413: the file is too large to upload. Pass its URL instead, and our server downloads it"
				apiErr.sentinel = ErrInvalidAudio
			}
			return nil, apiErr
		}
		return nil, &AudDSerializationError{Message: "Unparseable response", RawText: string(resp.RawBody)}
	}
	body := resp.JSONBody
	if body["status"] == "error" {
		// custom_catalog_context = true → SubscriptionError → CustomCatalogAccessError.
		return nil, raiseFromErrorResponse(body, resp.HTTPStatus, resp.RequestID, true)
	}
	if body["status"] != "success" {
		return nil, &AudDAPIError{
			ErrorCode:   0,
			Message:     fmt.Sprintf("Unexpected response status: %v", body["status"]),
			HTTPStatus:  resp.HTTPStatus,
			RequestID:   resp.RequestID,
			RawResponse: body,
		}
	}
	return body["result"], nil
}
