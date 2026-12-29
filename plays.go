package audd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"mime"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The API gives up after 1 minute for plays and after 2 minutes for a report.
// The SDK waits a bit longer than that for the answer.
const (
	playsTimeout  = 90 * time.Second
	reportTimeout = 150 * time.Second
)

// One request can ask for at most 92 days, so Plays splits a longer range into
// parts of 90 days. A rest of up to a day goes into the last part. A request of
// its own for "the last 5 seconds" would fail if the clock here is a bit fast,
// because that range would be in the server's future.
const (
	playsPart     = 90 * 24 * time.Hour
	playsLastPart = 91 * 24 * time.Hour
)

// StreamPlaysOptions says which plays Plays goes through.
type StreamPlaysOptions struct {
	// RadioIDs are the streams. Leave it nil for all of your streams, also the
	// ones you've deleted.
	RadioIDs []int
	// From and To are the time range, of any length: plays that started at
	// From or later, and before To. Without To, it ends now. Without From, it
	// starts 24 hours before To.
	From, To time.Time
	// Order is "asc" for the oldest plays first (the default), or "desc" for
	// the newest.
	Order string
	// PageSize is how many plays each request asks for, up to 1000 (100 by
	// default). A larger number is faster, but if your callbacks have data from
	// Apple Music or Spotify, 1000 plays can be 12 MB.
	PageSize int
	// ExtraParameters lets you pass additional form fields the typed
	// options don't cover. Typed fields take precedence on collision.
	ExtraParameters map[string]string
}

// Plays goes through all the plays of your streams in a time range, one after
// another. AudD stores the plays of all streams for 13 months, if the account
// has a callback URL (the first ones are from December 19, 2026).
//
//	plays := client.Streams().Plays(&audd.StreamPlaysOptions{RadioIDs: []int{7}, From: start, To: end})
//	for plays.Next() {
//		play := plays.Play()
//		fmt.Println(play.Timestamp, play.Song.Artist, "-", play.Song.Title)
//	}
//	if err := plays.Err(); err != nil {
//		log.Fatal(err)
//	}
//
// The plays are requested page by page while you read. With nil for the
// options, you get the last 24 hours of all your streams.
func (s *StreamsClient) Plays(opts *StreamPlaysOptions) *StreamPlaysIterator {
	return s.PlaysContext(context.Background(), opts)
}

// PlaysContext is Plays with a context for all of its requests.
func (s *StreamsClient) PlaysContext(ctx context.Context, opts *StreamPlaysOptions) *StreamPlaysIterator {
	var o StreamPlaysOptions
	if opts != nil {
		o = *opts
	}
	if o.Order == "" {
		o.Order = "asc"
	}
	if o.PageSize == 0 {
		o.PageSize = 100
	}
	it := &StreamPlaysIterator{s: s, ctx: ctx}
	ids, err := radioIDField(o.RadioIDs)
	if err != nil {
		it.err = err
		return it
	}
	add := func(from, to time.Time) {
		it.requests = append(it.requests, givenFields(o.ExtraParameters, map[string]string{
			"radio_id": ids, "from_time": timeField(from), "to_time": timeField(to),
			"order": o.Order, "limit": strconv.Itoa(o.PageSize),
		}))
	}
	from, end := o.From, o.To
	if end.IsZero() {
		end = time.Now()
	}
	// Such a range is a mistake, for example milliseconds that were read as
	// seconds, and it would be split into thousands of requests.
	if !from.IsZero() && end.After(from.AddDate(100, 0, 0)) {
		it.err = errors.New("audd: From and To are more than 100 years apart; leave To out to get the plays until now")
		return it
	}
	for !from.IsZero() && end.Sub(from) > playsLastPart {
		border := from.Add(playsPart)
		add(from, border)
		from = border
	}
	add(from, o.To)
	if o.Order == "desc" {
		slices.Reverse(it.requests)
	}
	return it
}

// StreamPlaysIterator goes through stored plays, see StreamsClient.Plays.
type StreamPlaysIterator struct {
	s        *StreamsClient
	ctx      context.Context
	requests []map[string]string // the next one for each part of the range that isn't done
	plays    []StreamPlay        // the rest of the current page
	play     StreamPlay
	err      error
}

// Next moves on to the next play, and requests more of them when it has to. It
// returns false after the last play or an error: look at Err then.
func (it *StreamPlaysIterator) Next() bool {
	for len(it.plays) == 0 {
		if it.err != nil || len(it.requests) == 0 {
			return false
		}
		page, err := it.s.playsPage(it.ctx, it.requests[0])
		if err != nil {
			it.err = err
			return false
		}
		it.plays = page.Plays
		if page.NextCursor == "" {
			it.requests = it.requests[1:]
		} else {
			it.requests[0] = nextPageFields(it.requests[0], page.NextCursor)
		}
	}
	it.play, it.plays = it.plays[0], it.plays[1:]
	return true
}

// nextPageFields returns the request for the page after a cursor. The cursor
// stands for the streams, the times and the order: the API refuses other values.
func nextPageFields(data map[string]string, cursor string) map[string]string {
	next := maps.Clone(data)
	for _, name := range []string{"radio_id", "from_time", "to_time", "order"} {
		delete(next, name)
	}
	next["cursor"] = cursor
	return next
}

// Play returns the play that Next moved to.
func (it *StreamPlaysIterator) Play() StreamPlay {
	return it.play
}

// Err returns the error that stopped Next, or nil if you've got all the plays.
// If the options are wrong, the error is there before the first Next.
func (it *StreamPlaysIterator) Err() error {
	return it.err
}

// StreamPlaysPageOptions says which plays PlaysPage returns.
type StreamPlaysPageOptions struct {
	// RadioIDs are the streams. Leave it nil for all of your streams, also the
	// ones you've deleted.
	RadioIDs []int
	// From and To are the time range, up to 92 days long: plays that started at
	// From or later, and before To. Without To, it ends now. Without From, it
	// starts 24 hours before To.
	From, To time.Time
	// Order is "asc" for the oldest plays first (the default), or "desc" for
	// the newest.
	Order string
	// Limit is how many plays you want on the page, up to 1000 (100 by default).
	Limit int
	// Cursor is the NextCursor of the page before this one. With a cursor, you
	// can leave out everything else.
	Cursor string
	// ExtraParameters lets you pass additional form fields the typed
	// options don't cover. Typed fields take precedence on collision.
	ExtraParameters map[string]string
}

// PlaysPage returns one page of the plays of your streams. See Plays, which
// gets all the pages.
func (s *StreamsClient) PlaysPage(opts *StreamPlaysPageOptions) (*StreamPlaysPage, error) {
	return s.PlaysPageContext(context.Background(), opts)
}

// PlaysPageContext is PlaysPage with a context.
func (s *StreamsClient) PlaysPageContext(ctx context.Context, opts *StreamPlaysPageOptions) (*StreamPlaysPage, error) {
	if opts == nil {
		opts = &StreamPlaysPageOptions{}
	}
	ids, err := radioIDField(opts.RadioIDs)
	if err != nil {
		return nil, err
	}
	limit := ""
	if opts.Limit != 0 {
		limit = strconv.Itoa(opts.Limit)
	}
	return s.playsPage(ctx, givenFields(opts.ExtraParameters, map[string]string{
		"radio_id": ids, "from_time": timeField(opts.From), "to_time": timeField(opts.To),
		"order": opts.Order, "limit": limit, "cursor": opts.Cursor,
	}))
}

func (s *StreamsClient) playsPage(ctx context.Context, data map[string]string) (*StreamPlaysPage, error) {
	resp, err := s.read(ctx, "getStreamPlays", data, playsTimeout)
	if err != nil {
		return nil, err
	}
	if _, err := s.c.decodeOrRaise(resp); err != nil {
		return nil, err
	}
	var body struct {
		Result StreamPlaysPage `json:"result"`
	}
	_ = json.Unmarshal(resp.RawBody, &body) // a result that isn't an object is a page without plays
	return &body.Result, nil
}

// StreamReportOptions says what an airplay report is about. From and To are
// required.
type StreamReportOptions struct {
	// From and To are the time range, up to 92 days long: plays that started at
	// From or later, and before To.
	From, To time.Time
	// RadioIDs are the streams. Leave it nil for all of your streams.
	RadioIDs []int
	// GroupBy is "stream,song,day" (the default), "stream,song", "song,day", or
	// "song".
	GroupBy string
	// TimeZone is the time zone for the days, for example "Europe/Berlin". It's
	// "UTC" by default.
	TimeZone string
	// ExtraParameters lets you pass additional form fields the typed
	// options don't cover. Typed fields take precedence on collision.
	ExtraParameters map[string]string
}

// Report counts how often each song was played on your streams.
func (s *StreamsClient) Report(opts *StreamReportOptions) ([]StreamReportRow, error) {
	return s.ReportContext(context.Background(), opts)
}

// ReportContext is Report with a context.
func (s *StreamsClient) ReportContext(ctx context.Context, opts *StreamReportOptions) ([]StreamReportRow, error) {
	data, err := reportFields(opts)
	if err != nil {
		return nil, err
	}
	resp, err := s.read(ctx, "getStreamReport", data, reportTimeout)
	if err != nil {
		return nil, err
	}
	body, err := s.c.decodeOrRaise(resp)
	if err != nil {
		return nil, err
	}
	return decodeLenientList[StreamReportRow](asMap(body["result"])["rows"]), nil
}

// ReportFile gets the rows of Report as a CSV or Excel file: format is "csv" or
// "xlsx".
//
//	file, err := client.Streams().ReportFile(&audd.StreamReportOptions{From: start, To: end}, "xlsx")
//	if err != nil {
//		log.Fatal(err)
//	}
//	err = os.WriteFile(file.Filename, file.Content, 0o644)
func (s *StreamsClient) ReportFile(opts *StreamReportOptions, format string) (*StreamReportFile, error) {
	return s.ReportFileContext(context.Background(), opts, format)
}

// ReportFileContext is ReportFile with a context.
func (s *StreamsClient) ReportFileContext(ctx context.Context, opts *StreamReportOptions, format string) (*StreamReportFile, error) {
	data, err := reportFields(opts)
	if err != nil {
		return nil, err
	}
	data["format"] = format
	resp, err := s.read(ctx, "getStreamReport", data, reportTimeout)
	if err != nil {
		return nil, err
	}
	if resp.JSONBody != nil || resp.HTTPStatus >= httpClientErrorFloor {
		if _, err := s.c.decodeOrRaise(resp); err != nil {
			return nil, err
		}
	}
	contentType, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	switch contentType {
	case "", "application/json", "text/html":
		return nil, &AudDSerializationError{
			Message: fmt.Sprintf("expected a %s file, got %q", format, contentType),
			RawText: string(resp.RawBody),
		}
	}
	_, params, _ := mime.ParseMediaType(resp.Header.Get("Content-Disposition"))
	// Only the name: a folder in it would be a surprise when the file is saved.
	name := params["filename"]
	name = strings.Trim(name[strings.LastIndexAny(name, `/\`)+1:], ". ")
	if name == "" {
		name = "audd-airplay." + format
	}
	return &StreamReportFile{Filename: name, Content: resp.RawBody}, nil
}

// reportFields returns the form fields that both kinds of report have.
func reportFields(opts *StreamReportOptions) (map[string]string, error) {
	if opts == nil || opts.From.IsZero() || opts.To.IsZero() {
		return nil, errors.New("audd: a report needs both From and To")
	}
	ids, err := radioIDField(opts.RadioIDs)
	if err != nil {
		return nil, err
	}
	return givenFields(opts.ExtraParameters, map[string]string{
		"from_time": timeField(opts.From), "to_time": timeField(opts.To), "radio_id": ids,
		"group_by": opts.GroupBy, "timezone": opts.TimeZone,
	}), nil
}

// read sends a request for plays or a report. limit is the time for each
// attempt, but WithStandardTimeout can make it longer.
func (s *StreamsClient) read(ctx context.Context, method string, data map[string]string, limit time.Duration) (*httpResponse, error) {
	if standard := s.c.standardTimeout; standard <= 0 || standard > limit {
		limit = standard
	}
	endpoint := apiBase + "/" + method + "/"
	obs := s.c.observeCall(method, endpoint)
	resp, err := retryDo(ctx, s.c.retryPolicy(RetryClassRead), func() (*httpResponse, error) {
		ctx, cancel := applyCallTimeout(ctx, limit)
		defer cancel()
		return s.c.longpollHTTP.postForm(ctx, endpoint, formFields{Data: data})
	})
	if err != nil {
		obs.fail()
		return nil, &AudDConnectionError{Cause: err}
	}
	obs.done(resp)
	return resp, nil
}

// givenFields returns the extra form fields, and the typed ones that have a
// value.
func givenFields(extra, typed map[string]string) map[string]string {
	data := map[string]string{}
	for k, v := range extra {
		data[k] = v
	}
	for k, v := range typed {
		if v != "" {
			data[k] = v
		}
	}
	return data
}

// radioIDField returns the IDs with commas between them, and "" for all streams.
func radioIDField(ids []int) (string, error) {
	if ids != nil && len(ids) == 0 {
		return "", errors.New("audd: RadioIDs is empty; leave it nil to ask for all of your streams")
	}
	texts := make([]string, len(ids))
	for i, id := range ids {
		texts[i] = strconv.Itoa(id)
	}
	return strings.Join(texts, ","), nil
}

// timeField returns whole seconds since 1970, and "" if there's no time.
func timeField(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return strconv.FormatInt(t.Unix(), 10)
}
