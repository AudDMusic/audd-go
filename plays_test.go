package audd

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Tests for stored plays and airplay reports: Plays, PlaysPage, Report,
// ReportFile.

const (
	playsPath  = "/getStreamPlays/"
	reportPath = "/getStreamReport/"
	oneDay     = 24 * time.Hour

	playFirst = `{"play_id": "pl_47960ecf3bd0259a", "start_time": 1797762703, "radio_id": 7,
		"timestamp": "2026-12-20 10:31:43", "play_length": 111, "results": [
		{"score": 100, "artist": "Alan Walker, A$AP Rocky", "title": "Live Fast (PUBGM)", "album": "Live Fast (PUBGM)",
		 "release_date": "2019-07-25", "label": "MER Recordings", "timecode": "00:42", "song_link": "https://lis.tn/LiveFastPUBGM"},
		{"score": 80, "artist": "Somebody Else", "title": "Live Fast (Cover)", "timecode": "00:42"}]}`
	playSecond = `{"play_id": "pl_1c05a7e2f4b8d913", "start_time": 1797762962, "radio_id": 8,
		"timestamp": "2026-12-20 10:36:02", "play_length": null, "results": [
		{"score": 87, "artist": "Alan Walker, A$AP Rocky", "title": "Live Fast (PUBGM)", "album": "Live Fast (PUBGM)",
		 "release_date": "2019-07-25", "label": "MER Recordings", "timecode": "00:09", "song_link": "https://lis.tn/LiveFastPUBGM",
		 "isrc": "NOG841903010", "upc": "886447859193"}]}`
	playThird = `{"play_id": "pl_5e21bb07c96f3a48", "start_time": 1797763215, "radio_id": 7,
		"timestamp": "2026-12-20 10:40:15", "play_length": 187, "results": [{"score": 100, "timecode": "00:31", "audio_id": 146}]}`

	reportRows = `{"rows": [
		{"radio_id": 7, "date": "2026-12-20", "artist": "Alan Walker, A$AP Rocky", "title": "Live Fast (PUBGM)",
		 "album": "Live Fast (PUBGM)", "label": "MER Recordings", "isrc": "", "upc": "", "plays": 14, "play_length": 1554},
		{"radio_id": 7, "date": "2026-12-20", "artist": "", "title": "", "album": "", "label": "", "isrc": "", "upc": "",
		 "audio_id": 146, "plays": 2, "play_length": 374},
		{"radio_id": 8, "date": "2026-12-20", "artist": "Alan Walker, A$AP Rocky", "title": "Live Fast (PUBGM)",
		 "album": "Live Fast (PUBGM)", "label": "MER Recordings", "isrc": "NOG841903010", "upc": "886447859193", "plays": 3, "play_length": 0}]}`

	reportCSV = "radio_id,date,artist,title,album,label,isrc,upc,audio_id,plays,play_length\r\n" +
		"7,2026-12-20,Bj\u00f6rk,\"Army of Me, live\",,,,,,14,1554\r\n"
	reportXLSX = "PK\x03\x04\xff\x00\r\n"
	xlsxType   = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
)

var playsStart = time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC) // 1797724800

type fields = map[string]string

// reply is one response of a playsServer. The status is 200 if it's 0. The
// content type is JSON if it's "", and "-" sends none.
type reply struct {
	status            int
	contentType, name string
	body              string
}

func success(result string) reply {
	return reply{body: `{"status": "success", "result": ` + result + `}`}
}

func failure(code int, message string) reply {
	return reply{body: fmt.Sprintf(`{"status": "error", "error": {"error_code": %d, "error_message": %q}}`, code, message)}
}

// onePage is a page with these plays. The cursor is a JSON value.
func onePage(cursor string, plays ...string) reply {
	return success(`{"plays": [` + strings.Join(plays, ",") + `], "next_cursor": ` + cursor + `}`)
}

// csvReply is a CSV file with this Content-Disposition header.
func csvReply(disposition string) reply {
	return reply{contentType: "text/csv; charset=utf-8", name: disposition, body: reportCSV}
}

// playsServer gives its replies one after another, and keeps what was asked.
type playsServer struct {
	asked  []fields // without the api_token
	tokens []string
}

func newPlaysServer(t *testing.T, path string, replies ...reply) (*Client, *playsServer) {
	t.Helper()
	got := &playsServer{}
	c, _ := newMockClient(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, path, r.URL.Path)
		assert.NoError(t, r.ParseMultipartForm(1<<20))
		asked := fields{}
		for name, values := range r.MultipartForm.Value {
			asked[name] = strings.Join(values, " and ")
		}
		got.tokens = append(got.tokens, asked["api_token"])
		delete(asked, "api_token")
		got.asked = append(got.asked, asked)
		if len(got.asked) > len(replies) {
			t.Errorf("request %d wasn't expected: %v", len(got.asked), asked)
			return
		}
		a := replies[len(got.asked)-1]
		switch a.contentType {
		case "":
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
		case "-":
			w.Header()["Content-Type"] = nil
		default:
			w.Header().Set("Content-Type", a.contentType)
		}
		if a.name != "" {
			w.Header().Set("Content-Disposition", a.name)
		}
		if a.status != 0 {
			w.WriteHeader(a.status)
		}
		_, _ = w.Write([]byte(a.body))
	})
	t.Cleanup(func() { _ = c.Close() })
	return c, got
}

// readAll goes through the plays and returns their IDs.
func readAll(plays *StreamPlaysIterator) []string {
	ids := []string{}
	for plays.Next() {
		ids = append(ids, plays.Play().PlayID)
	}
	return ids
}

// --- One page of plays ---

func TestPlaysPage_ReturnsTypedPlays(t *testing.T) {
	c, got := newPlaysServer(t, playsPath, onePage(`"abc"`, playFirst, playSecond, playThird))
	page, err := c.Streams().PlaysPage(&StreamPlaysPageOptions{
		RadioIDs: []int{7, 8}, From: playsStart, To: playsStart.Add(oneDay), Order: "desc", Limit: 3,
	})
	require.NoError(t, err)
	assert.Equal(t, []fields{{
		"radio_id": "7,8", "from_time": "1797724800", "to_time": "1797811200", "order": "desc", "limit": "3",
	}}, got.asked)
	assert.Equal(t, []string{"test-token"}, got.tokens)
	assert.Equal(t, "abc", page.NextCursor)
	require.Len(t, page.Plays, 3)

	first := page.Plays[0]
	assert.Equal(t, "pl_47960ecf3bd0259a", first.PlayID)
	assert.Equal(t, int64(1797762703), first.StartTime)
	assert.Equal(t, int64(7), first.RadioID)
	assert.Equal(t, "2026-12-20 10:31:43", first.Timestamp)
	assert.Equal(t, 111, first.PlayLength)
	assert.Equal(t, "Alan Walker, A$AP Rocky", first.Song.Artist)
	assert.Equal(t, "Live Fast (PUBGM)", first.Song.Title)
	assert.Equal(t, "2019-07-25", first.Song.ReleaseDate)
	assert.Equal(t, "https://lis.tn/LiveFastPUBGM", first.Song.SongLink)
	require.Len(t, first.Alternatives, 1)
	assert.Equal(t, "Live Fast (Cover)", first.Alternatives[0].Title)
	assert.Empty(t, first.Extras, "PlayID and StartTime aren't unknown fields")
	assert.Equal(t, playFirst, string(first.RawResponse), "exactly as the API sent it")

	second := page.Plays[1]
	assert.Zero(t, second.PlayLength, "null")
	assert.Equal(t, "NOG841903010", second.Song.ISRC)
	assert.Equal(t, "886447859193", second.Song.UPC)
	assert.Empty(t, second.Alternatives)

	third := page.Plays[2]
	require.NotNil(t, third.Song.AudioID)
	assert.Equal(t, 146, *third.Song.AudioID)
	assert.Empty(t, third.Song.Artist)

	// Code for a callback's match also works with a play.
	title := func(m StreamCallbackMatch) string { return m.Song.Title }
	assert.Equal(t, "Live Fast (PUBGM)", title(first.StreamCallbackMatch))
}

func TestPlaysPage_SendsNothingThatWasNotGiven(t *testing.T) {
	c, got := newPlaysServer(t, playsPath, onePage("null"), onePage("null"), success(`{}`))
	page, err := c.Streams().PlaysPage(nil)
	require.NoError(t, err)
	assert.Empty(t, page.Plays)
	assert.Empty(t, page.NextCursor)
	_, err = c.Streams().PlaysPage(&StreamPlaysPageOptions{})
	require.NoError(t, err)
	page, err = c.Streams().PlaysPage(&StreamPlaysPageOptions{Cursor: "abc"})
	require.NoError(t, err)
	assert.Empty(t, page.NextCursor)
	assert.Equal(t, []fields{{}, {}, {"cursor": "abc"}}, got.asked)
}

func TestPlaysPage_ToleratesWrongTypes(t *testing.T) {
	odd := `{"play_id": 5, "start_time": "1797762703", "radio_id": "7", "timestamp": 1, "play_length": "long",
		"results": ["no song", {"score": "87", "artist": 50, "title": ["x"]}], "new_field": {"a": 1}}`
	c, _ := newPlaysServer(t, playsPath,
		success(`{"plays": ["no play", `+odd+`, {"play_id": "pl_1"}], "next_cursor": "", "total": 2}`),
		success(`{"plays": [null, `+playFirst+`], "next_cursor": 5}`),
		success(`{"plays": "none", "next_cursor": {}}`), success(`null`), success(`["x"]`), success(`"x"`),
	)
	page, err := c.Streams().PlaysPage(nil)
	require.NoError(t, err)
	assert.Empty(t, page.NextCursor)
	assert.Equal(t, "2", string(page.Extras["total"]))
	assert.Len(t, page.Extras, 1)
	assert.Contains(t, string(page.RawResponse), `"total": 2`)
	require.Len(t, page.Plays, 2, "an entry that isn't an object is skipped")

	first := page.Plays[0]
	assert.Equal(t, "5", first.PlayID)
	assert.Equal(t, int64(1797762703), first.StartTime)
	assert.Equal(t, int64(7), first.RadioID)
	assert.Equal(t, "1", first.Timestamp)
	assert.Zero(t, first.PlayLength)
	assert.Equal(t, 87, first.Song.Score)
	assert.Equal(t, "50", first.Song.Artist)
	assert.Empty(t, first.Song.Title)
	assert.Equal(t, `{"a": 1}`, string(first.Extras["new_field"]))
	assert.Len(t, first.Extras, 1)

	second := page.Plays[1]
	assert.Equal(t, "pl_1", second.PlayID, "a play without a song isn't dropped")
	assert.Equal(t, StreamCallbackSong{}, second.Song)
	assert.Empty(t, second.Alternatives)

	page, err = c.Streams().PlaysPage(nil)
	require.NoError(t, err)
	require.Len(t, page.Plays, 1, "null isn't a play")
	assert.Equal(t, "pl_47960ecf3bd0259a", page.Plays[0].PlayID)
	assert.Equal(t, "5", page.NextCursor)

	for i := 0; i < 4; i++ {
		page, err = c.Streams().PlaysPage(nil)
		require.NoError(t, err)
		assert.Empty(t, page.Plays)
		assert.Empty(t, page.NextCursor)
	}
}

func TestPlaysPage_ErrorsOfTheAPI(t *testing.T) {
	tooLong := "Getting stream plays failed: from `from_time` to `to_time` can be at most 93 days."
	c, _ := newPlaysServer(t, playsPath, failure(612, tooLong),
		failure(904, "Getting stream plays failed: getStreamPlays is not available with your api_token."),
		reply{contentType: "text/html", body: "<html>Sign in to this network</html>"},
		reply{status: 502, contentType: "text/html", body: "<html>502</html>"})
	_, err := c.Streams().PlaysPage(&StreamPlaysPageOptions{From: time.Unix(1, 0), To: playsStart})
	assert.ErrorIs(t, err, ErrInvalidRequest)
	var apiErr *AudDAPIError
	require.True(t, errors.As(err, &apiErr))
	assert.Equal(t, 612, apiErr.ErrorCode)
	assert.Equal(t, tooLong, apiErr.Message)
	for _, want := range []error{ErrSubscription, ErrSerialization, ErrServer} {
		page, err := c.Streams().PlaysPage(nil)
		assert.ErrorIs(t, err, want)
		assert.Nil(t, page)
	}
}

// --- Times and streams ---

func TestPlaysPage_SendsTimesInWholeSeconds(t *testing.T) {
	c, got := newPlaysServer(t, playsPath, onePage("null"), onePage("null"))
	for _, opts := range []StreamPlaysPageOptions{
		{
			From: time.Date(2026, 12, 20, 1, 0, 0, 0, time.FixedZone("Berlin", 3600)),
			To:   time.Date(2026, 12, 20, 23, 59, 59, 999999999, time.UTC),
		},
		{From: time.UnixMilli(-1500), To: time.Unix(0, 0)}, // 1970 is a time like any other
	} {
		o := opts
		_, err := c.Streams().PlaysPage(&o)
		require.NoError(t, err)
	}
	assert.Equal(t, []fields{
		{"from_time": "1797724800", "to_time": "1797811199"},
		{"from_time": "-2", "to_time": "0"},
	}, got.asked)
}

func TestPlaysAndReports_RefuseAnEmptyListOfStreams(t *testing.T) {
	c, _ := newPlaysServer(t, "nothing is sent")
	day := playsStart.Add(oneDay)
	plays := c.Streams().Plays(&StreamPlaysOptions{RadioIDs: []int{}, From: playsStart})
	atOnce := plays.Err()
	assert.False(t, plays.Next())
	_, page := c.Streams().PlaysPage(&StreamPlaysPageOptions{RadioIDs: []int{}})
	_, rows := c.Streams().Report(&StreamReportOptions{RadioIDs: []int{}, From: playsStart, To: day})
	_, file := c.Streams().ReportFile(&StreamReportOptions{RadioIDs: []int{}, From: playsStart, To: day}, "csv")
	for _, err := range []error{atOnce, plays.Err(), page, rows, file} {
		assert.ErrorContains(t, err, "RadioIDs is empty")
	}
}

func TestPlays_RefusesARangeThatCannotBeRight(t *testing.T) {
	c, _ := newPlaysServer(t, "nothing is sent")
	for _, opts := range []*StreamPlaysOptions{
		{From: playsStart, To: time.Unix(playsStart.UnixMilli(), 0)}, // milliseconds read as seconds
		{From: playsStart, To: playsStart.AddDate(100, 0, 1)},
		{From: time.Unix(0, 0).AddDate(-200, 0, 0)},
	} {
		plays := c.Streams().Plays(opts)
		assert.ErrorContains(t, plays.Err(), "more than 100 years apart; leave To out", "%v", opts)
		assert.False(t, plays.Next())
	}
}

func TestReports_NeedBothTimes(t *testing.T) {
	c, _ := newPlaysServer(t, "nothing is sent")
	for _, opts := range []*StreamReportOptions{nil, {}, {From: playsStart}, {To: playsStart}} {
		_, err := c.Streams().Report(opts)
		assert.ErrorContains(t, err, "From and To")
		_, err = c.Streams().ReportFile(opts, "csv")
		assert.ErrorContains(t, err, "From and To")
	}
}

func TestPlaysAndReports_ExtraParameters(t *testing.T) {
	extra := fields{"new": "1", "radio_id": "9", "timezone": "Asia/Tokyo"}
	c, got := newPlaysServer(t, playsPath, onePage(`"one"`, playFirst), onePage("null", playSecond), onePage("null"))
	plays := c.Streams().Plays(&StreamPlaysOptions{RadioIDs: []int{7}, ExtraParameters: extra})
	assert.Len(t, readAll(plays), 2)
	_, err := c.Streams().PlaysPage(&StreamPlaysPageOptions{Cursor: "abc", ExtraParameters: extra})
	require.NoError(t, err)
	assert.Equal(t, []fields{
		{"radio_id": "7", "order": "asc", "limit": "100", "new": "1", "timezone": "Asia/Tokyo"}, // the typed field wins
		{"cursor": "one", "limit": "100", "new": "1", "timezone": "Asia/Tokyo"},                 // the cursor stands for the streams
		{"cursor": "abc", "new": "1", "radio_id": "9", "timezone": "Asia/Tokyo"},
	}, got.asked)

	c, got = newPlaysServer(t, reportPath, success(reportRows), csvReply(""))
	opts := &StreamReportOptions{From: playsStart, To: playsStart.Add(oneDay), TimeZone: "Europe/Berlin", ExtraParameters: extra}
	_, err = c.Streams().Report(opts)
	require.NoError(t, err)
	_, err = c.Streams().ReportFile(opts, "csv")
	require.NoError(t, err)
	assert.Equal(t, []fields{
		{"from_time": "1797724800", "to_time": "1797811200", "timezone": "Europe/Berlin", "new": "1", "radio_id": "9"},
		{"from_time": "1797724800", "to_time": "1797811200", "timezone": "Europe/Berlin", "new": "1", "radio_id": "9", "format": "csv"},
	}, got.asked)
	assert.Equal(t, fields{"new": "1", "radio_id": "9", "timezone": "Asia/Tokyo"}, extra, "the caller's map stays as it was")
}

// The API refuses other values for what the cursor stands for.
func TestPlays_LaterPagesLeaveOutWhatTheCursorStandsFor(t *testing.T) {
	c, got := newPlaysServer(t, playsPath, onePage(`"one"`), onePage("null"))
	extra := fields{"new": "1", "radio_id": "9", "from_time": "5", "to_time": "6", "order": "up"}
	assert.Empty(t, readAll(c.Streams().Plays(&StreamPlaysOptions{ExtraParameters: extra})))
	assert.Equal(t, []fields{
		{"new": "1", "radio_id": "9", "from_time": "5", "to_time": "6", "order": "asc", "limit": "100"},
		{"new": "1", "cursor": "one", "limit": "100"},
	}, got.asked)
}

// --- All the plays ---

func TestPlays_GoesThroughAllThePages(t *testing.T) {
	c, got := newPlaysServer(t, playsPath,
		onePage(`"one"`, playFirst, playSecond), onePage(`"two"`), onePage("null", playThird))
	opts := &StreamPlaysOptions{RadioIDs: []int{7}, From: playsStart, To: playsStart.Add(oneDay), PageSize: 2}
	plays := c.Streams().Plays(opts)
	require.NoError(t, plays.Err())
	assert.Empty(t, got.asked, "the first request is sent when the first play is read")
	opts.RadioIDs[0], opts.PageSize = 8, 9 // the iterator already has its parameters

	require.True(t, plays.Next())
	assert.Equal(t, "Alan Walker, A$AP Rocky", plays.Play().Song.Artist)
	assert.Equal(t, "pl_47960ecf3bd0259a", plays.Play().PlayID, "only Next moves on")
	require.True(t, plays.Next())
	assert.Equal(t, "pl_1c05a7e2f4b8d913", plays.Play().PlayID)
	assert.Len(t, got.asked, 1, "the next page is requested when it's needed")

	assert.Equal(t, []string{"pl_5e21bb07c96f3a48"}, readAll(plays), "an empty page with a cursor isn't the end")
	assert.False(t, plays.Next())
	require.NoError(t, plays.Err())
	assert.Equal(t, []fields{
		{"radio_id": "7", "from_time": "1797724800", "to_time": "1797811200", "order": "asc", "limit": "2"},
		{"cursor": "one", "limit": "2"},
		{"cursor": "two", "limit": "2"},
	}, got.asked)
}

func TestPlays_WithoutTimesLeavesThemToTheAPI(t *testing.T) {
	c, got := newPlaysServer(t, playsPath, onePage(`""`, playFirst), success(`{"plays": [`+playFirst+`]}`), onePage("null"))
	assert.Len(t, readAll(c.Streams().Plays(nil)), 1)
	opts := &StreamPlaysOptions{}
	assert.Len(t, readAll(c.Streams().Plays(opts)), 1)
	assert.Equal(t, &StreamPlaysOptions{}, opts, "the caller's options stay as they were")
	assert.Empty(t, readAll(c.Streams().Plays(&StreamPlaysOptions{To: playsStart, Order: "desc"})))
	assert.Equal(t, []fields{
		{"order": "asc", "limit": "100"},
		{"order": "asc", "limit": "100"},
		{"to_time": "1797724800", "order": "desc", "limit": "100"},
	}, got.asked)
}

func TestPlays_SplitsALongRange(t *testing.T) {
	for _, order := range []string{"asc", "desc"} {
		replies := []reply{onePage("null", playFirst), onePage(`"more"`), onePage("null"), onePage("null"), onePage("null"), onePage("null", playSecond)}
		c, got := newPlaysServer(t, playsPath, replies...)
		plays := c.Streams().Plays(&StreamPlaysOptions{
			RadioIDs: []int{7, 8}, From: playsStart, To: playsStart.Add(400*oneDay + 5*time.Second), Order: order, PageSize: 10,
		})
		assert.Equal(t, []string{"pl_47960ecf3bd0259a", "pl_1c05a7e2f4b8d913"}, readAll(plays), "a part without plays isn't the end")
		require.NoError(t, plays.Err())

		// 0 to 90 days, 90 to 180, ... 360 to 400 days and 5 seconds.
		var want []fields
		for days := 0; days < 400; days += 90 {
			to := playsStart.Unix() + int64(days+90)*86400
			if days == 360 {
				to = playsStart.Unix() + 400*86400 + 5
			}
			want = append(want, fields{
				"radio_id": "7,8", "order": order, "limit": "10",
				"from_time": strconv.FormatInt(playsStart.Unix()+int64(days)*86400, 10), "to_time": strconv.FormatInt(to, 10),
			})
		}
		if order == "desc" {
			for i, j := 0, len(want)-1; i < j; i, j = i+1, j-1 {
				want[i], want[j] = want[j], want[i]
			}
		}
		next := fields{"cursor": "more", "limit": "10"}
		want = append(want[:2], append([]fields{next}, want[2:]...)...)
		assert.Equal(t, want, got.asked)
	}
}

func TestPlays_SplitsOnlyWhatIsTooLong(t *testing.T) {
	for days, requests := range map[time.Duration]int{1: 1, 90: 1, 91: 1, 92: 2, 93: 2, 180: 2, 181: 2, 182: 3} {
		// A bit more than whole days: the part of a second doesn't make a part of its own.
		c, got := newPlaysServer(t, playsPath, onePage("null"), onePage("null"), onePage("null"))
		to := playsStart.Add(days*oneDay + 999*time.Millisecond)
		plays := c.Streams().Plays(&StreamPlaysOptions{From: playsStart.Add(999 * time.Millisecond), To: to})
		assert.Empty(t, readAll(plays))
		require.NoError(t, plays.Err())
		assert.Len(t, got.asked, requests, "%d days", days)
		for i, asked := range got.asked {
			from, _ := strconv.ParseInt(asked["from_time"], 10, 64)
			until, _ := strconv.ParseInt(asked["to_time"], 10, 64)
			assert.Greater(t, until, from, "%d days", days)
			assert.LessOrEqual(t, until-from, int64(93*86400), "%d days", days)
			if i > 0 {
				assert.Equal(t, got.asked[i-1]["to_time"], asked["from_time"], "no gap, and nothing twice")
			}
		}
	}
}

func TestPlays_FromLongAgoUntilNow(t *testing.T) {
	// The program worked out its start 5 seconds ago. The last request must
	// not ask for these 5 seconds only: if the clock here is some seconds
	// fast, they are in the server's future, and it refuses such a range.
	from := time.Now().Add(-180*oneDay - 5*time.Second)
	border := strconv.FormatInt(from.Add(90*oneDay).Unix(), 10)
	oldest := fields{"from_time": strconv.FormatInt(from.Unix(), 10), "to_time": border, "order": "asc", "limit": "100"}
	newest := fields{"from_time": border, "order": "asc", "limit": "100"} // the server knows when it's now
	c, got := newPlaysServer(t, playsPath, onePage("null"), onePage("null"))
	assert.Empty(t, readAll(c.Streams().Plays(&StreamPlaysOptions{From: from})))
	assert.Equal(t, []fields{oldest, newest}, got.asked)

	oldest["order"], newest["order"] = "desc", "desc"
	c, got = newPlaysServer(t, playsPath, onePage("null"), onePage("null"))
	assert.Empty(t, readAll(c.Streams().Plays(&StreamPlaysOptions{From: from, Order: "desc"})))
	assert.Equal(t, []fields{newest, oldest}, got.asked)
}

func TestPlays_StopsAtAnError(t *testing.T) {
	c, got := newPlaysServer(t, playsPath, onePage(`"one"`, playFirst), failure(900, "the token isn't active"))
	plays := c.Streams().Plays(nil)
	assert.Equal(t, []string{"pl_47960ecf3bd0259a"}, readAll(plays))
	assert.ErrorIs(t, plays.Err(), ErrAuthentication)
	assert.False(t, plays.Next())
	assert.ErrorIs(t, plays.Err(), ErrAuthentication)
	assert.Len(t, got.asked, 2, "nothing is sent after an error")
}

func TestPlays_UsesTheCurrentToken(t *testing.T) {
	c, got := newPlaysServer(t, playsPath, onePage(`"one"`, playFirst), onePage("null", playSecond))
	plays := c.Streams().Plays(nil)
	require.True(t, plays.Next())
	require.NoError(t, c.SetAPIToken("new-token"))
	require.True(t, plays.Next())
	assert.Equal(t, []string{"test-token", "new-token"}, got.tokens)
}

// --- The report ---

func TestReport_ReturnsTypedRows(t *testing.T) {
	c, got := newPlaysServer(t, reportPath, success(reportRows),
		success(`{"rows": [{"artist": "A", "upc": 886447859193, "plays": "3", "play_length": null, "new_field": 1}, "no row", null, {}]}`),
		success(`{"rows": []}`), success(`{}`), success(`null`), success(`[]`))
	opts := &StreamReportOptions{
		From: playsStart, To: playsStart.Add(oneDay), RadioIDs: []int{7, 8}, GroupBy: "stream,song,day", TimeZone: "Europe/Berlin",
	}
	rows, err := c.Streams().Report(opts)
	require.NoError(t, err)
	require.Len(t, rows, 3)
	first := rows[0]
	assert.JSONEq(t, `{"radio_id": 7, "date": "2026-12-20", "artist": "Alan Walker, A$AP Rocky", "title": "Live Fast (PUBGM)",
		"album": "Live Fast (PUBGM)", "label": "MER Recordings", "isrc": "", "upc": "", "plays": 14, "play_length": 1554}`, string(first.RawResponse))
	assert.Empty(t, first.Extras)
	first.RawResponse, first.Extras = nil, nil
	assert.Equal(t, StreamReportRow{
		RadioID: 7, Date: "2026-12-20", Artist: "Alan Walker, A$AP Rocky", Title: "Live Fast (PUBGM)",
		Album: "Live Fast (PUBGM)", Label: "MER Recordings", Plays: 14, PlayLength: 1554,
	}, first)
	require.NotNil(t, rows[1].AudioID)
	assert.Equal(t, 146, *rows[1].AudioID)
	assert.Equal(t, []string{"NOG841903010", "886447859193"}, []string{rows[2].ISRC, rows[2].UPC})
	assert.Empty(t, rows[1].Extras)

	rows, err = c.Streams().Report(&StreamReportOptions{From: playsStart, To: playsStart.Add(oneDay), GroupBy: "song"})
	require.NoError(t, err)
	require.Len(t, rows, 2, "an entry that isn't an object is skipped")
	assert.Equal(t, `1`, string(rows[0].Extras["new_field"]))
	assert.Equal(t, StreamReportRow{
		Artist: "A", UPC: "886447859193", Plays: 3, Extras: rows[0].Extras, RawResponse: rows[0].RawResponse,
	}, rows[0])
	assert.Nil(t, rows[1].AudioID)

	for i := 0; i < 4; i++ {
		rows, err = c.Streams().Report(opts)
		require.NoError(t, err)
		assert.Empty(t, rows)
	}
	assert.Equal(t, []fields{
		{"from_time": "1797724800", "to_time": "1797811200", "radio_id": "7,8", "group_by": "stream,song,day", "timezone": "Europe/Berlin"},
		{"from_time": "1797724800", "to_time": "1797811200", "group_by": "song"},
	}, got.asked[:2])
}

func TestReport_ErrorOfTheAPI(t *testing.T) {
	c, _ := newPlaysServer(t, reportPath, failure(612, "at most 93 days"), reply{status: 404, contentType: "text/html", body: "<html>404</html>"})
	opts := &StreamReportOptions{From: time.Unix(1, 0), To: playsStart}
	_, err := c.Streams().Report(opts)
	assert.ErrorIs(t, err, ErrInvalidRequest)
	_, err = c.Streams().Report(opts)
	assert.ErrorIs(t, err, ErrServer)
}

func TestReportFile_ReturnsTheFile(t *testing.T) {
	c, got := newPlaysServer(t, reportPath,
		csvReply(`attachment; filename="audd-airplay-20261220-20261220.csv"`), reply{contentType: xlsxType, body: reportXLSX})
	opts := &StreamReportOptions{From: playsStart, To: playsStart.Add(oneDay), TimeZone: "UTC"}
	file, err := c.Streams().ReportFile(opts, "csv")
	require.NoError(t, err)
	assert.Equal(t, reportCSV, string(file.Content))
	assert.Equal(t, "audd-airplay-20261220-20261220.csv", file.Filename)
	for _, shown := range []string{fmt.Sprint(file), fmt.Sprint(*file), fmt.Sprintf("%+v", file)} {
		assert.Equal(t, fmt.Sprintf("audd-airplay-20261220-20261220.csv (%d bytes)", len(reportCSV)), shown)
	}

	opts.RadioIDs, opts.GroupBy = []int{7}, "song"
	file, err = c.Streams().ReportFile(opts, "xlsx")
	require.NoError(t, err)
	assert.Equal(t, []byte(reportXLSX), file.Content)
	assert.Equal(t, "audd-airplay.xlsx", file.Filename)
	assert.Equal(t, []fields{
		{"from_time": "1797724800", "to_time": "1797811200", "timezone": "UTC", "format": "csv"},
		{"from_time": "1797724800", "to_time": "1797811200", "timezone": "UTC", "format": "xlsx", "radio_id": "7", "group_by": "song"},
	}, got.asked)
}

func TestReportFile_TheNameHasNoFolder(t *testing.T) {
	for disposition, want := range map[string]string{
		`attachment; filename=plain.csv`:                "plain.csv",
		`attachment; filename="../../etc/name.csv"`:     "name.csv",
		`attachment; filename="C:\reports\name.csv"`:    "name.csv",
		`attachment; filename="/tmp\mixed/up\name.csv"`: "name.csv",
		`attachment; filename=".."`:                     "audd-airplay.csv",
		`attachment; filename=" . "`:                    "audd-airplay.csv",
		`attachment; filename="reports/"`:               "audd-airplay.csv",
		`attachment; filename=""`:                       "audd-airplay.csv",
		`attachment`:                                    "audd-airplay.csv",
		`;;;`:                                           "audd-airplay.csv",
		``:                                              "audd-airplay.csv",
	} {
		c, _ := newPlaysServer(t, reportPath, csvReply(disposition))
		file, err := c.Streams().ReportFile(&StreamReportOptions{From: playsStart, To: playsStart.Add(oneDay)}, "csv")
		require.NoError(t, err)
		assert.Equal(t, want, file.Filename, disposition)
	}
}

func TestReportFile_OnlyAFileIsAFile(t *testing.T) {
	for _, tc := range []struct {
		name string
		reply
		want error
	}{
		{"an error of the API", failure(612, "at most 93 days"), ErrInvalidRequest},
		{"an error with an HTTP status", reply{status: 400, body: failure(906, "`timezone` must be an IANA name").body}, ErrInvalidRequest},
		{"JSON without an error", success(reportRows), ErrSerialization},
		{"JSON that ends too early", reply{body: `{"status": "succ`}, ErrSerialization},
		{"a web page", reply{contentType: "text/html; charset=utf-8", body: "<html>Sign in to this network</html>"}, ErrSerialization},
		{"no content type", reply{contentType: "-", body: reportCSV}, ErrSerialization},
		{"HTTP 404", reply{status: 404, contentType: "text/csv", body: reportCSV}, ErrServer},
		{"HTTP 502", reply{status: 502, contentType: "text/html", body: "<html>502</html>"}, ErrServer},
	} {
		c, _ := newPlaysServer(t, reportPath, tc.reply)
		file, err := c.Streams().ReportFile(&StreamReportOptions{From: playsStart, To: playsStart.Add(oneDay)}, "csv")
		assert.ErrorIs(t, err, tc.want, tc.name)
		assert.Nil(t, file, tc.name)
		var unreadable *AudDSerializationError
		if errors.As(err, &unreadable) {
			assert.Contains(t, unreadable.Message, "csv", tc.name)
			assert.Equal(t, tc.body, unreadable.RawText, tc.name)
		}
	}
}

// --- Repeating, time limits, contexts, events ---

// playsCalls has every new method once, in both forms.
func playsCalls(ctx context.Context, s *StreamsClient) map[string]func() error {
	report := &StreamReportOptions{From: playsStart, To: playsStart.Add(oneDay)}
	return map[string]func() error{
		"Plays":             func() error { p := s.Plays(nil); readAll(p); return p.Err() },
		"PlaysContext":      func() error { p := s.PlaysContext(ctx, nil); readAll(p); return p.Err() },
		"PlaysPage":         func() error { _, err := s.PlaysPage(nil); return err },
		"PlaysPageContext":  func() error { _, err := s.PlaysPageContext(ctx, nil); return err },
		"Report":            func() error { _, err := s.Report(report); return err },
		"ReportContext":     func() error { _, err := s.ReportContext(ctx, report); return err },
		"ReportFile":        func() error { _, err := s.ReportFile(report, "csv"); return err },
		"ReportFileContext": func() error { _, err := s.ReportFileContext(ctx, report, "csv"); return err },
	}
}

// answerFor is a good response for the request of any of these methods.
func answerFor(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.FormValue("format") != "":
		w.Header().Set("Content-Type", "text/csv")
		_, _ = w.Write([]byte(reportCSV))
	case r.URL.Path == reportPath:
		_, _ = w.Write([]byte(success(reportRows).body))
	default:
		_, _ = w.Write([]byte(onePage("null", playFirst).body))
	}
}

func TestPlaysAndReports_AreRepeatedLikeOtherReads(t *testing.T) {
	requests := 0
	c, srv := newMockClient(t, func(w http.ResponseWriter, r *http.Request) {
		requests++
		switch requests {
		case 1:
			w.WriteHeader(http.StatusTooManyRequests)
		case 2:
			w.WriteHeader(http.StatusBadGateway)
		default:
			answerFor(w, r)
		}
	})
	defer func() { _ = c.Close() }()
	c.maxAttempts, c.backoffFactor = 3, time.Microsecond
	transport := &limitTransport{rewriteTransport: rewriteTransport{base: srv.URL}}
	c.longpollHTTP.hc.Transport = transport
	for name, call := range playsCalls(context.Background(), c.Streams()) {
		requests, transport.deadlines = 0, nil
		assert.NoError(t, call(), name)
		assert.Equal(t, 3, requests, name)
		require.Len(t, transport.deadlines, 3, name)
		assert.True(t, transport.deadlines[2].After(transport.deadlines[0]), "%s: every attempt has the whole time", name)
	}
}

// limitTransport keeps how long each request may take.
type limitTransport struct {
	rewriteTransport
	deadlines []time.Time
	limits    []time.Duration // 0 if there's no limit
}

func (l *limitTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	limit := time.Duration(0)
	deadline, ok := r.Context().Deadline()
	if ok {
		limit = time.Until(deadline).Round(time.Second)
	}
	l.deadlines, l.limits = append(l.deadlines, deadline), append(l.limits, limit)
	return l.rewriteTransport.RoundTrip(r)
}

func TestPlaysAndReports_WaitLongerThanTheServer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(20 * time.Millisecond)
		answerFor(w, r)
	}))
	t.Cleanup(srv.Close)
	for _, tc := range []struct {
		standard      time.Duration
		plays, report time.Duration
	}{
		{5 * time.Millisecond, 90 * time.Second, 150 * time.Second}, // too short for these calls
		{2 * time.Minute, 2 * time.Minute, 150 * time.Second},       // a longer one counts here, too
		{0, 0, 0}, // no limit at all
		{-1, 0, 0},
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
			for name, call := range playsCalls(context.Background(), c.Streams()) {
				transport.limits = nil
				require.NoError(t, call(), "%s, standard timeout %s", name, tc.standard)
				want := tc.plays
				if strings.HasPrefix(name, "Report") {
					want = tc.report
				}
				assert.Equal(t, []time.Duration{want}, transport.limits, "%s, standard timeout %s", name, tc.standard)
			}
			_ = c.Close()
		}
	}
}

func TestPlaysAndReports_UseTheContext(t *testing.T) {
	c, _ := newMockClient(t, answerFor)
	defer func() { _ = c.Close() }()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for name, call := range playsCalls(ctx, c.Streams()) {
		if err := call(); strings.HasSuffix(name, "Context") {
			assert.ErrorIs(t, err, context.Canceled, name)
			assert.ErrorIs(t, err, ErrConnection, name)
		} else {
			assert.NoError(t, err, name)
		}
	}
}

func TestPlaysAndReports_EmitEventsLikeOtherStreamCalls(t *testing.T) {
	var events []string
	c, _ := newMockClient(t, answerFor)
	defer func() { _ = c.Close() }()
	c.onEvent = func(e AudDEvent) { events = append(events, e.Kind+" "+e.Method+" "+e.URL) }
	calls := playsCalls(context.Background(), c.Streams())
	for name, method := range map[string]string{"Plays": "getStreamPlays", "Report": "getStreamReport", "ReportFile": "getStreamReport"} {
		events = nil
		require.NoError(t, calls[name]())
		url := "https://api.audd.io/" + method + "/"
		assert.Equal(t, []string{"request " + method + " " + url, "response " + method + " " + url}, events, name)
	}
	c.longpollHTTP.hc.Transport = failingTransport{}
	events = nil
	assert.ErrorIs(t, calls["Report"](), ErrConnection)
	assert.Equal(t, []string{
		"request getStreamReport https://api.audd.io/getStreamReport/", "exception getStreamReport https://api.audd.io/getStreamReport/",
	}, events)
}
