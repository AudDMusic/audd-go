package audd

import (
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDeriveLongpollCategory_StableAndCorrectLength(t *testing.T) {
	cat := DeriveLongpollCategory("test", 7)
	assert.Len(t, cat, 9)
	// Stable: same inputs → same output.
	assert.Equal(t, cat, DeriveLongpollCategory("test", 7))
	// Different inputs → different output.
	assert.NotEqual(t, cat, DeriveLongpollCategory("test", 8))
	assert.NotEqual(t, cat, DeriveLongpollCategory("other", 7))
}

func TestDeriveLongpollCategory_OnlyHexChars(t *testing.T) {
	cat := DeriveLongpollCategory("test", 7)
	for _, r := range cat {
		assert.True(t,
			(r >= '0' && r <= '9') || (r >= 'a' && r <= 'f'),
			"unexpected non-hex char %q in %q", r, cat,
		)
	}
}

func TestParseCallback_Match(t *testing.T) {
	body := []byte(`{"status":"success","result":{"radio_id":7,"timestamp":"2020-04-13 10:31:43","play_length":111,"results":[{"artist":"A","title":"T","score":100}]}}`)
	match, notif, err := ParseCallback(body)
	require.NoError(t, err)
	require.NotNil(t, match)
	require.Nil(t, notif)
	assert.Equal(t, int64(7), match.RadioID)
	assert.Equal(t, 111, match.PlayLength)
	assert.Equal(t, "A", match.Song.Artist)
	assert.Equal(t, "T", match.Song.Title)
	assert.Equal(t, 100, match.Song.Score)
	assert.Empty(t, match.Alternatives)
}

func TestParseCallback_MatchWithAlternatives(t *testing.T) {
	body := []byte(`{"status":"success","result":{"radio_id":7,"timestamp":"x","results":[{"artist":"A","title":"T","score":100},{"artist":"A2","title":"T2","score":80}]}}`)
	match, _, err := ParseCallback(body)
	require.NoError(t, err)
	require.NotNil(t, match)
	assert.Equal(t, "A", match.Song.Artist)
	require.Len(t, match.Alternatives, 1)
	assert.Equal(t, "A2", match.Alternatives[0].Artist)
}

func TestParseCallback_Notification(t *testing.T) {
	body := []byte(`{"status":"-","notification":{"radio_id":3,"stream_running":false,"notification_code":650,"notification_message":"can't connect"},"time":1587939136}`)
	match, notif, err := ParseCallback(body)
	require.NoError(t, err)
	require.Nil(t, match)
	require.NotNil(t, notif)
	assert.Equal(t, 3, notif.RadioID)
	require.NotNil(t, notif.StreamRunning)
	assert.False(t, *notif.StreamRunning)
	assert.Equal(t, 650, notif.NotificationCode)
	assert.Equal(t, 1587939136, notif.Time)
}

func TestParseCallback_BadJSON(t *testing.T) {
	_, _, err := ParseCallback([]byte(`not json`))
	require.Error(t, err)
}

func TestParseCallback_NeitherResultNorNotification(t *testing.T) {
	_, _, err := ParseCallback([]byte(`{"foo":"bar"}`))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "neither")
}

func TestParseCallback_SongFromYourCatalogHasItsAudioID(t *testing.T) {
	match, _, err := ParseCallback([]byte(`{"result":{"radio_id":7,"results":[{"audio_id":"42"}]}}`))
	require.NoError(t, err)
	require.NotNil(t, match.Song.AudioID)
	assert.Equal(t, 42, *match.Song.AudioID)
	assert.NotContains(t, match.Song.Extras, "audio_id")
}

// A field of the wrong type stays at its zero value and costs nothing else.
func TestParseCallback_FieldsOfTheWrongType(t *testing.T) {
	match, _, err := ParseCallback([]byte(`{"result":{"radio_id":[7],"timestamp":{"a":1},"play_length":[1],"results":[1,null,"x",{"title":7,"score":"85"}]}}`))
	require.NoError(t, err)
	assert.Zero(t, match.RadioID)
	assert.Empty(t, match.Timestamp)
	assert.Zero(t, match.PlayLength)
	assert.Equal(t, "7", match.Song.Title)
	assert.Equal(t, 85, match.Song.Score)
	assert.Empty(t, match.Alternatives)

	_, notif, err := ParseCallback([]byte(`{"notification":{"radio_id":[3],"stream_running":[1],"notification_code":{"a":1},"notification_message":"can't connect"},"time":{"a":1}}`))
	require.NoError(t, err)
	assert.Zero(t, notif.RadioID)
	assert.Nil(t, notif.StreamRunning)
	assert.Zero(t, notif.NotificationCode)
	assert.Zero(t, notif.Time)
	assert.Equal(t, "can't connect", notif.NotificationMessage)
}

// A number that doesn't fit an int leaves its field empty and costs nothing else.
func TestParseCallback_NumberThatDoesNotFit(t *testing.T) {
	for _, number := range []string{
		`1e19`, `-1e19`, `1e999`, `99999999999999999999`, `-99999999999999999999`, `9223372036854775808`,
		`"1e19"`, `"99999999999999999999"`,
	} {
		body := `{"result":{"radio_id":#,"play_length":#,"results":[{"title":"T","score":#,"audio_id":#}]}}`
		match, _, err := ParseCallback([]byte(strings.ReplaceAll(body, "#", number)))
		require.NoError(t, err, number)
		assert.Zero(t, match.RadioID, number)
		assert.Zero(t, match.PlayLength, number)
		assert.Equal(t, "T", match.Song.Title, number)
		assert.Zero(t, match.Song.Score, number)
		assert.Nil(t, match.Song.AudioID, number)

		body = `{"notification":{"radio_id":#,"notification_code":#,"notification_message":"can't connect"},"time":#}`
		_, notif, err := ParseCallback([]byte(strings.ReplaceAll(body, "#", number)))
		require.NoError(t, err, number)
		assert.Zero(t, notif.RadioID, number)
		assert.Zero(t, notif.NotificationCode, number)
		assert.Zero(t, notif.Time, number)
		assert.Equal(t, "can't connect", notif.NotificationMessage, number)
	}
}

func TestParseCallback_TimeAsText(t *testing.T) {
	_, notif, err := ParseCallback([]byte(`{"notification":{"radio_id":3},"time":"1766358000"}`))
	require.NoError(t, err)
	assert.Equal(t, 1766358000, notif.Time)
}

func TestParseCallback_NotificationOfTheWrongKindNeverHidesAResult(t *testing.T) {
	for _, notification := range []string{`null`, `"x"`, `[]`, `[1]`} {
		match, notif, err := ParseCallback([]byte(`{"notification":` + notification + `,"result":{"results":[{"title":"T"}]}}`))
		require.NoError(t, err, notification)
		assert.Nil(t, notif, notification)
		require.NotNil(t, match, notification)
		assert.Equal(t, "T", match.Song.Title)
	}
}

func TestParseCallback_NotACallbackIsASerializationError(t *testing.T) {
	for _, body := range []string{
		``, `hello`, `null`, `7`, `"x"`, `[]`, `{}`,
		`{"notification":null}`, `{"notification":[]}`, `{"notification":"x"}`,
		`{"result":null}`, `{"result":[]}`, `{"result":"x"}`,
	} {
		match, notif, err := ParseCallback([]byte(body))
		require.ErrorIs(t, err, ErrSerialization, body)
		assert.Nil(t, match, body)
		assert.Nil(t, notif, body)
	}
}

func TestAddReturnToURL_Empty_NoChange(t *testing.T) {
	got, err := addReturnToURL("https://x", "")
	require.NoError(t, err)
	assert.Equal(t, "https://x", got)
}

func TestAddReturnToURL_AppendsCSV(t *testing.T) {
	got, err := addReturnToURL("https://x", "apple_music,spotify")
	require.NoError(t, err)
	parsed, _ := url.Parse(got)
	assert.Equal(t, "apple_music,spotify", parsed.Query().Get("return"))
}

func TestAddReturnToURL_PreservesExistingQuery(t *testing.T) {
	got, err := addReturnToURL("https://x?foo=1", "deezer")
	require.NoError(t, err)
	parsed, _ := url.Parse(got)
	assert.Equal(t, "1", parsed.Query().Get("foo"))
	assert.Equal(t, "deezer", parsed.Query().Get("return"))
}

func TestAddReturnToURL_DuplicateReturn_ErrsOut(t *testing.T) {
	_, err := addReturnToURL("https://x?return=apple_music", "spotify")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "already contains")
}

func TestJoinProviders(t *testing.T) {
	assert.Equal(t, "", JoinProviders())
	assert.Equal(t, "apple_music", JoinProviders("apple_music"))
	assert.Equal(t, "apple_music,spotify", JoinProviders("apple_music", "spotify"))
	assert.Equal(t, "apple_music,spotify,deezer", JoinProviders("apple_music", "spotify", "deezer"))
}
