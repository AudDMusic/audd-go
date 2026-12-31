package audd

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"reflect"
	"strconv"
	"strings"
)

// Forward compatibility: every typed model captures unknown JSON fields into
// an `Extras map[string]json.RawMessage` field plus the full `RawResponse`
// blob. New AudD response keys round-trip through these without an SDK
// release.

// AppleMusicMetadata is the Apple Music metadata block on a recognition.
// All fields are best-effort optional — the AudD payload is rich and changes
// over time.
type AppleMusicMetadata struct {
	ArtistName       string `json:"artistName,omitempty"`
	URL              string `json:"url,omitempty"`
	DurationInMillis int    `json:"durationInMillis,omitempty"`
	Name             string `json:"name,omitempty"`
	ISRC             string `json:"isrc,omitempty"`
	AlbumName        string `json:"albumName,omitempty"`
	TrackNumber      int    `json:"trackNumber,omitempty"`
	ComposerName     string `json:"composerName,omitempty"`
	DiscNumber       int    `json:"discNumber,omitempty"`
	ReleaseDate      string `json:"releaseDate,omitempty"`

	Extras      map[string]json.RawMessage `json:"-"`
	RawResponse json.RawMessage            `json:"-"`
}

// SpotifyMetadata is the Spotify metadata block on a recognition.
type SpotifyMetadata struct {
	ID          string `json:"id,omitempty"`
	Name        string `json:"name,omitempty"`
	DurationMs  int    `json:"duration_ms,omitempty"`
	Explicit    bool   `json:"explicit,omitempty"`
	Popularity  int    `json:"popularity,omitempty"`
	TrackNumber int    `json:"track_number,omitempty"`
	Type        string `json:"type,omitempty"`
	URI         string `json:"uri,omitempty"`

	Extras      map[string]json.RawMessage `json:"-"`
	RawResponse json.RawMessage            `json:"-"`
}

// DeezerMetadata is the Deezer metadata block.
type DeezerMetadata struct {
	ID       int    `json:"id,omitempty"`
	Title    string `json:"title,omitempty"`
	Duration int    `json:"duration,omitempty"`
	Link     string `json:"link,omitempty"`

	Extras      map[string]json.RawMessage `json:"-"`
	RawResponse json.RawMessage            `json:"-"`
}

// NapsterMetadata is the Napster metadata block.
//
// Deprecated: Napster has shut down, and the API no longer returns its data.
type NapsterMetadata struct {
	ID         string `json:"id,omitempty"`
	Name       string `json:"name,omitempty"`
	ISRC       string `json:"isrc,omitempty"`
	ArtistName string `json:"artistName,omitempty"`
	AlbumName  string `json:"albumName,omitempty"`

	Extras      map[string]json.RawMessage `json:"-"`
	RawResponse json.RawMessage            `json:"-"`
}

// MusicBrainzEntry is one entry in the `musicbrainz` array.
type MusicBrainzEntry struct {
	ID     string          `json:"id"`
	Score  json.RawMessage `json:"score,omitempty"` // server returns int OR string
	Title  string          `json:"title,omitempty"`
	Length int             `json:"length,omitempty"`

	Extras      map[string]json.RawMessage `json:"-"`
	RawResponse json.RawMessage            `json:"-"`
}

// Recognition is the typed result of Client.Recognize. Public-DB matches
// populate Artist/Title/etc.; custom-DB matches populate AudioID instead.
// Use IsPublicMatch / IsCustomMatch to discriminate.
type Recognition struct {
	Timecode    string              `json:"timecode"`
	AudioID     *int                `json:"audio_id,omitempty"`
	Artist      string              `json:"artist,omitempty"`
	Title       string              `json:"title,omitempty"`
	Album       string              `json:"album,omitempty"`
	ReleaseDate string              `json:"release_date,omitempty"`
	Label       string              `json:"label,omitempty"`
	SongLink    string              `json:"song_link,omitempty"`
	ISRC        string              `json:"isrc,omitempty"`
	UPC         string              `json:"upc,omitempty"`
	AppleMusic  *AppleMusicMetadata `json:"apple_music,omitempty"`
	Spotify     *SpotifyMetadata    `json:"spotify,omitempty"`
	Deezer      *DeezerMetadata     `json:"deezer,omitempty"`
	// Deprecated: Napster has shut down, and the API no longer returns its data.
	Napster     *NapsterMetadata   `json:"napster,omitempty"`
	MusicBrainz []MusicBrainzEntry `json:"musicbrainz,omitempty"`

	Extras      map[string]json.RawMessage `json:"-"`
	RawResponse json.RawMessage            `json:"-"`
}

// recognitionKnownKeys is the canonical-keys list used by extras-extraction.
// Update when adding a new typed field on Recognition.
var recognitionKnownKeys = map[string]bool{
	"timecode": true, "audio_id": true, "artist": true, "title": true,
	"album": true, "release_date": true, "label": true, "song_link": true,
	"isrc": true, "upc": true,
	"apple_music": true, "spotify": true, "deezer": true, "napster": true,
	"musicbrainz": true,
}

// extrasFromRaw returns the subset of raw keys not in `known`.
func extrasFromRaw(raw map[string]json.RawMessage, known map[string]bool) map[string]json.RawMessage {
	out := map[string]json.RawMessage{}
	for k, v := range raw {
		if !known[k] {
			out[k] = v
		}
	}
	return out
}

// lenientUnmarshal decodes a JSON object into dst field by field, best-effort:
// a field whose wire value has the wrong type is coerced when the value is
// convertible (a numeric string into a number field, a number into a string
// field, ...) and otherwise skipped so it keeps its zero value — the whole
// decode never fails on a wrong-typed field. Only an undecodable JSON object
// returns an error.
//
// dst must be a pointer to a struct; fields are matched by their `json` tag.
// The raw key→value map is returned so callers can extract Extras from it.
func lenientUnmarshal(data []byte, dst any) (map[string]json.RawMessage, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, err
	}
	v := reflect.ValueOf(dst).Elem()
	t := v.Type()
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name == "" || name == "-" {
			continue
		}
		rawVal, ok := raw[name]
		if !ok || string(rawVal) == "null" {
			continue
		}
		fv := v.Field(i)
		if !fv.CanSet() {
			continue
		}
		target := reflect.New(f.Type)
		if err := json.Unmarshal(rawVal, target.Interface()); err != nil {
			// A list with some bad elements keeps the good ones.
			if f.Type.Kind() == reflect.Slice && f.Type.Elem().Kind() != reflect.Uint8 {
				lenientSliceInto(rawVal, fv)
				continue
			}
			// Wrong-typed field: coerce when convertible, otherwise degrade
			// to the zero value.
			coerceScalar(rawVal, fv)
			continue
		}
		fv.Set(target.Elem())
	}
	return raw, nil
}

// lenientSliceInto decodes a JSON array into the slice fv element by element,
// skipping elements that don't decode. A value that isn't an array leaves fv
// at its zero value.
func lenientSliceInto(data json.RawMessage, fv reflect.Value) {
	var items []json.RawMessage
	if err := json.Unmarshal(data, &items); err != nil {
		return
	}
	out := reflect.MakeSlice(fv.Type(), 0, len(items))
	for _, item := range items {
		if string(item) == "null" {
			continue
		}
		elem := reflect.New(fv.Type().Elem())
		if err := json.Unmarshal(item, elem.Interface()); err != nil {
			continue
		}
		out = reflect.Append(out, elem.Elem())
	}
	fv.Set(out)
}

// decodeLenientList decodes an already-parsed JSON value (as found in a
// response's map[string]any) into a []T, element by element. Elements that
// don't decode (and null elements) are skipped; a value that isn't a list
// yields an empty slice.
func decodeLenientList[T any](v any) []T {
	items, _ := v.([]any)
	out := make([]T, 0, len(items))
	for _, item := range items {
		if item == nil {
			continue
		}
		b, err := json.Marshal(item)
		if err != nil {
			continue
		}
		var elem T
		if err := json.Unmarshal(b, &elem); err != nil {
			continue
		}
		out = append(out, elem)
	}
	return out
}

// coerceScalar converts a mismatched scalar wire value into the field's type
// when the conversion is unambiguous:
//
//   - string field ← number or bool: rendered ("85", "8.5", "true").
//   - integer field ← float (truncated), strict numeric string, or bool (0/1).
//   - float field ← strict numeric string.
//   - bool field ← number (!= 0) or a recognized boolean string
//     ("true"/"1"/"yes"/"on" and "false"/"0"/"no"/"off"/"", case-insensitive).
//
// Anything unconvertible (garbage strings, objects, arrays, numbers that don't
// fit the field's type) leaves the field at its zero value and returns false.
// Numeric strings parse strictly: the whole trimmed string must be a finite
// number.
func coerceScalar(raw json.RawMessage, fv reflect.Value) bool {
	if fv.Kind() == reflect.Ptr {
		inner := reflect.New(fv.Type().Elem())
		if coerceScalar(raw, inner.Elem()) {
			fv.Set(inner)
			return true
		}
		return false
	}
	var src any
	if err := json.Unmarshal(raw, &src); err != nil {
		return false
	}
	switch fv.Kind() {
	case reflect.String:
		switch s := src.(type) {
		case float64:
			fv.SetString(strconv.FormatFloat(s, 'f', -1, 64))
			return true
		case bool:
			fv.SetString(strconv.FormatBool(s))
			return true
		}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		switch s := src.(type) {
		case float64:
			// A JSON integer that fits decodes directly; what reaches
			// coercion is a float or too large. Truncate.
			return setWholePart(fv, s)
		case string:
			if f, ok := strictParseFloat(s); ok {
				return setWholePart(fv, f)
			}
		case bool:
			var n int64
			if s {
				n = 1
			}
			return setIntChecked(fv, n)
		}
	case reflect.Float32, reflect.Float64:
		if s, ok := src.(string); ok {
			if f, parsed := strictParseFloat(s); parsed {
				fv.SetFloat(f)
				return true
			}
		}
	case reflect.Bool:
		switch s := src.(type) {
		case float64:
			fv.SetBool(s != 0)
			return true
		case string:
			if b, ok := boolFromString(s); ok {
				fv.SetBool(b)
				return true
			}
		}
	}
	return false
}

// setWholePart assigns the whole part of f unless it doesn't fit the field's
// integer type.
func setWholePart(fv reflect.Value, f float64) bool {
	// Outside this range the conversion below gives an arbitrary integer.
	if f < math.MinInt64 || f >= -math.MinInt64 {
		return false
	}
	return setIntChecked(fv, int64(f))
}

// setIntChecked assigns n unless it overflows the field's integer width.
func setIntChecked(fv reflect.Value, n int64) bool {
	if fv.OverflowInt(n) {
		return false
	}
	fv.SetInt(n)
	return true
}

// strictParseFloat parses a numeric string: the entire trimmed string must be
// a finite number ("85", " 8.5 " parse; "85abc", "NaN", "Infinity" do not).
func strictParseFloat(s string) (float64, bool) {
	f, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	return f, true
}

// boolFromString maps recognized boolean strings; anything else is not coerced.
func boolFromString(s string) (value, ok bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "true", "1", "yes", "on":
		return true, true
	case "false", "0", "no", "off", "":
		return false, true
	default:
		return false, false
	}
}

// UnmarshalJSON populates Extras + RawResponse alongside the typed fields.
// Wrong-typed fields degrade to their zero values instead of failing the call.
func (r *Recognition) UnmarshalJSON(data []byte) error {
	raw, err := lenientUnmarshal(data, r)
	if err != nil {
		return err
	}
	r.Extras = extrasFromRaw(raw, recognitionKnownKeys)
	r.RawResponse = append(r.RawResponse[:0], data...)
	return nil
}

// IsCustomMatch reports whether this is a custom-DB match (audio_id populated).
func (r *Recognition) IsCustomMatch() bool { return r.AudioID != nil }

// IsPublicMatch reports whether this is a public-DB match (artist/title set,
// audio_id absent).
func (r *Recognition) IsPublicMatch() bool {
	return r.AudioID == nil && (r.Artist != "" || r.Title != "")
}

// ThumbnailURL returns the cover-art URL for lis.tn-hosted song_links, else "".
// YouTube and other hosts return "".
func (r *Recognition) ThumbnailURL() string {
	return lisTnURL(r.SongLink, "thumb")
}

// StreamingProvider names a streaming service that StreamingURL has links for.
type StreamingProvider string

const (
	ProviderSpotify    StreamingProvider = "spotify"
	ProviderAppleMusic StreamingProvider = "apple_music"
	ProviderDeezer     StreamingProvider = "deezer"
	ProviderYouTube    StreamingProvider = "youtube"

	// Deprecated: Napster has shut down. StreamingURL returns "" for it.
	ProviderNapster StreamingProvider = "napster"
)

// allStreamingProviders is the iteration order for StreamingURLs.
var allStreamingProviders = []StreamingProvider{
	ProviderSpotify, ProviderAppleMusic, ProviderDeezer, ProviderYouTube,
}

// lisTnKeys has what to add to a lis.tn link to be redirected to a provider.
var lisTnKeys = map[StreamingProvider]string{
	ProviderSpotify:    "spotify",
	ProviderAppleMusic: "apple",
	ProviderDeezer:     "deezer",
	ProviderYouTube:    "youtube",
}

// lisTnURL returns "<songLink>?<key>" only when songLink is on lis.tn.
// Returns "" for non-lis.tn links and when songLink or key is empty. lis.tn
// 302-redirects "<songLink>?spotify" → that song's Spotify page (etc).
func lisTnURL(songLink, key string) string {
	if songLink == "" || key == "" {
		return ""
	}
	u, err := url.Parse(songLink)
	if err != nil || u.Hostname() != "lis.tn" {
		return ""
	}
	sep := "?"
	if u.RawQuery != "" {
		sep = "&"
	}
	return songLink + sep + key
}

// directStreamingURL pulls a direct provider URL out of the corresponding
// metadata block when the user requested it via ReturnMetadata. Empty string if not
// available.
func (r *Recognition) directStreamingURL(provider StreamingProvider) string {
	switch provider {
	case ProviderAppleMusic:
		if r.AppleMusic != nil && r.AppleMusic.URL != "" {
			return r.AppleMusic.URL
		}
		if u, ok := r.Extras["apple_music"]; ok {
			var am struct {
				URL string `json:"url"`
			}
			if json.Unmarshal(u, &am) == nil && am.URL != "" {
				return am.URL
			}
		}
	case ProviderSpotify:
		if r.Spotify != nil {
			if v := spotifyDirectURL(r.Spotify.Extras, r.Spotify.URI); v != "" {
				return v
			}
		}
		if u, ok := r.Extras["spotify"]; ok {
			var sp struct {
				ExternalURLs map[string]string `json:"external_urls"`
				URI          string            `json:"uri"`
			}
			if json.Unmarshal(u, &sp) == nil {
				if v := sp.ExternalURLs["spotify"]; v != "" {
					return v
				}
				if sp.URI != "" {
					return sp.URI
				}
			}
		}
	case ProviderDeezer:
		if r.Deezer != nil && r.Deezer.Link != "" {
			return r.Deezer.Link
		}
		if u, ok := r.Extras["deezer"]; ok {
			var dz struct {
				Link string `json:"link"`
			}
			if json.Unmarshal(u, &dz) == nil && dz.Link != "" {
				return dz.Link
			}
		}
	}
	return ""
}

// spotifyDirectURL resolves a Spotify URL from the block's extras
// (external_urls.spotify) with the typed URI as fallback.
func spotifyDirectURL(extras map[string]json.RawMessage, uri string) string {
	if raw, ok := extras["external_urls"]; ok {
		var ext map[string]string
		if json.Unmarshal(raw, &ext) == nil && ext["spotify"] != "" {
			return ext["spotify"]
		}
	}
	return uri
}

// stringFromRaw decodes a raw JSON value as a string, or "" when absent or
// not a string.
func stringFromRaw(raw json.RawMessage) string {
	if raw == nil {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return ""
	}
	return s
}

// StreamingURL returns a direct or redirect URL for a streaming provider.
//
// Resolution order:
//  1. Direct URL from the metadata block (apple_music.url,
//     spotify.external_urls.spotify, deezer.link) when the user requested
//     that provider via ReturnMetadata. Direct = no redirect, faster.
//  2. lis.tn redirect, such as "<SongLink>?spotify", when SongLink is on lis.tn.
//  3. "" otherwise. YouTube has no metadata-block fallback.
func (r *Recognition) StreamingURL(provider StreamingProvider) string {
	if direct := r.directStreamingURL(provider); direct != "" {
		return direct
	}
	return lisTnURL(r.SongLink, lisTnKeys[provider])
}

// StreamingURLs returns the union of all providers with a resolvable URL —
// direct or via lis.tn redirect. Empty map when neither path resolves.
func (r *Recognition) StreamingURLs() map[StreamingProvider]string {
	out := map[StreamingProvider]string{}
	for _, p := range allStreamingProviders {
		if u := r.StreamingURL(p); u != "" {
			out[p] = u
		}
	}
	return out
}

// PreviewURL returns the first available 30-second preview URL across
// apple_music.previews[0].url → spotify.preview_url → deezer.preview, in that
// priority order. Empty string if no metadata block carries a preview.
//
// Note: previews are governed by the respective providers' terms of use
// (Apple Music, Spotify, Deezer). The SDK consumer is responsible for honoring
// caching/attribution/redistribution constraints.
func (r *Recognition) PreviewURL() string {
	if r.AppleMusic != nil {
		if u := applePreviewURL(r.AppleMusic.Extras["previews"]); u != "" {
			return u
		}
	}
	if am, ok := r.Extras["apple_music"]; ok {
		var amp struct {
			Previews json.RawMessage `json:"previews"`
		}
		if json.Unmarshal(am, &amp) == nil {
			if u := applePreviewURL(amp.Previews); u != "" {
				return u
			}
		}
	}
	if r.Spotify != nil {
		if u := stringFromRaw(r.Spotify.Extras["preview_url"]); u != "" {
			return u
		}
	}
	if sp, ok := r.Extras["spotify"]; ok {
		var sps struct {
			PreviewURL string `json:"preview_url"`
		}
		if json.Unmarshal(sp, &sps) == nil && sps.PreviewURL != "" {
			return sps.PreviewURL
		}
	}
	if r.Deezer != nil {
		if u := stringFromRaw(r.Deezer.Extras["preview"]); u != "" {
			return u
		}
	}
	if dz, ok := r.Extras["deezer"]; ok {
		var dzs struct {
			Preview string `json:"preview"`
		}
		if json.Unmarshal(dz, &dzs) == nil && dzs.Preview != "" {
			return dzs.Preview
		}
	}
	return ""
}

// applePreviewURL extracts previews[0].url from a raw apple_music `previews`
// array, or "" when absent/mistyped.
func applePreviewURL(raw json.RawMessage) string {
	if raw == nil {
		return ""
	}
	var previews []struct {
		URL string `json:"url"`
	}
	if json.Unmarshal(raw, &previews) != nil || len(previews) == 0 {
		return ""
	}
	return previews[0].URL
}

// StreamingURL returns the lis.tn redirect URL for a streaming provider, or
// "" when SongLink is non-lis.tn (EnterpriseMatch doesn't have full metadata
// blocks; only the lis.tn redirect path applies).
func (m *EnterpriseMatch) StreamingURL(provider StreamingProvider) string {
	return lisTnURL(m.SongLink, lisTnKeys[provider])
}

// StreamingURLs returns all providers with a lis.tn redirect URL available.
func (m *EnterpriseMatch) StreamingURLs() map[StreamingProvider]string {
	out := map[StreamingProvider]string{}
	for _, p := range allStreamingProviders {
		if u := m.StreamingURL(p); u != "" {
			out[p] = u
		}
	}
	return out
}

// EnterpriseMatch is one match within a chunk of the enterprise endpoint's
// response. Multiple matches per file are common. Public-DB matches populate
// Artist/Title/etc.; custom-DB matches populate AudioID instead. Use
// IsPublicMatch / IsCustomMatch to discriminate.
type EnterpriseMatch struct {
	Score       int    `json:"score"`
	Timecode    string `json:"timecode"`
	AudioID     *int   `json:"audio_id,omitempty"`
	Artist      string `json:"artist,omitempty"`
	Title       string `json:"title,omitempty"`
	Album       string `json:"album,omitempty"`
	ReleaseDate string `json:"release_date,omitempty"`
	Label       string `json:"label,omitempty"`
	ISRC        string `json:"isrc,omitempty"`
	UPC         string `json:"upc,omitempty"`
	SongLink    string `json:"song_link,omitempty"`
	StartOffset int    `json:"start_offset,omitempty"`
	EndOffset   int    `json:"end_offset,omitempty"`

	// StartSeconds and EndSeconds locate the match within the uploaded file,
	// in seconds: the chunk's offset in the file plus the fragment-relative
	// StartOffset/EndOffset. nil when the chunk carried no usable offset;
	// EndSeconds also when the match has no EndOffset.
	// Computed by the SDK during flatten, not present on the wire.
	StartSeconds *float64 `json:"-"`
	EndSeconds   *float64 `json:"-"`

	Extras      map[string]json.RawMessage `json:"-"`
	RawResponse json.RawMessage            `json:"-"`
}

var enterpriseMatchKnownKeys = map[string]bool{
	"score": true, "timecode": true, "audio_id": true, "artist": true,
	"title": true, "album": true, "release_date": true, "label": true, "isrc": true,
	"upc": true, "song_link": true, "start_offset": true, "end_offset": true,
}

// UnmarshalJSON for EnterpriseMatch. Wrong-typed fields degrade to zero values.
func (m *EnterpriseMatch) UnmarshalJSON(data []byte) error {
	raw, err := lenientUnmarshal(data, m)
	if err != nil {
		return err
	}
	m.Extras = extrasFromRaw(raw, enterpriseMatchKnownKeys)
	m.RawResponse = append(m.RawResponse[:0], data...)
	return nil
}

// IsCustomMatch reports whether this is a custom-DB match (audio_id populated).
func (m *EnterpriseMatch) IsCustomMatch() bool { return m.AudioID != nil }

// IsPublicMatch reports whether this is a public-DB match (artist/title set,
// audio_id absent).
func (m *EnterpriseMatch) IsPublicMatch() bool {
	return m.AudioID == nil && (m.Artist != "" || m.Title != "")
}

// ThumbnailURL returns the cover-art URL for lis.tn-hosted song_links, else "".
func (m *EnterpriseMatch) ThumbnailURL() string {
	if m.SongLink == "" {
		return ""
	}
	u, err := url.Parse(m.SongLink)
	if err != nil || u.Hostname() != "lis.tn" {
		return ""
	}
	sep := "?"
	if u.RawQuery != "" {
		sep = "&"
	}
	return m.SongLink + sep + "thumb"
}

// EnterpriseChunkResult wraps an array of matches for a single processed
// chunk of the enterprise upload (the response has one element per chunk).
type EnterpriseChunkResult struct {
	Songs  []EnterpriseMatch `json:"songs"`
	Offset string            `json:"offset"`

	Extras      map[string]json.RawMessage `json:"-"`
	RawResponse json.RawMessage            `json:"-"`
}

// Stream describes one running stream subscription.
type Stream struct {
	RadioID          int    `json:"radio_id"`
	URL              string `json:"url"`
	StreamRunning    bool   `json:"stream_running"`
	LongpollCategory string `json:"longpoll_category,omitempty"`

	Extras      map[string]json.RawMessage `json:"-"`
	RawResponse json.RawMessage            `json:"-"`
}

var streamKnownKeys = map[string]bool{
	"radio_id": true, "url": true, "stream_running": true, "longpoll_category": true,
}

func (s *Stream) UnmarshalJSON(data []byte) error {
	raw, err := lenientUnmarshal(data, s)
	if err != nil {
		return err
	}
	s.Extras = extrasFromRaw(raw, streamKnownKeys)
	s.RawResponse = append(s.RawResponse[:0], data...)
	return nil
}

// CatalogSong is a song in your custom catalog.
type CatalogSong struct {
	AudioID    int `json:"audio_id"`    // the ID that you added the song with
	DurationMs int `json:"duration_ms"` // how long the song is, in milliseconds

	Extras      map[string]json.RawMessage `json:"-"`
	RawResponse json.RawMessage            `json:"-"`
}

var catalogSongKnownKeys = map[string]bool{"audio_id": true, "duration_ms": true}

func (s *CatalogSong) UnmarshalJSON(data []byte) error {
	raw, err := lenientUnmarshal(data, s)
	if err != nil {
		return err
	}
	s.Extras = extrasFromRaw(raw, catalogSongKnownKeys)
	s.RawResponse = append(s.RawResponse[:0], data...)
	return nil
}

// StreamCallbackSong is one candidate song in a recognition match. A match's
// Song is the top match; its Alternatives are other candidates for the same
// play.
//
// AudioID is set only on a song from your custom catalog: the audio_id you
// added it with.
type StreamCallbackSong struct {
	AudioID     *int                `json:"audio_id,omitempty"`
	Score       int                 `json:"score"`
	Artist      string              `json:"artist"`
	Title       string              `json:"title"`
	Album       string              `json:"album,omitempty"`
	ReleaseDate string              `json:"release_date,omitempty"`
	Label       string              `json:"label,omitempty"`
	SongLink    string              `json:"song_link,omitempty"`
	ISRC        string              `json:"isrc,omitempty"`
	UPC         string              `json:"upc,omitempty"`
	AppleMusic  *AppleMusicMetadata `json:"apple_music,omitempty"`
	Spotify     *SpotifyMetadata    `json:"spotify,omitempty"`
	Deezer      *DeezerMetadata     `json:"deezer,omitempty"`
	// Deprecated: Napster has shut down, and the API no longer returns its data.
	Napster     *NapsterMetadata   `json:"napster,omitempty"`
	MusicBrainz []MusicBrainzEntry `json:"musicbrainz,omitempty"`

	Extras map[string]json.RawMessage `json:"-"`
}

// StreamCallbackMatch is one recognition event from a stream callback or
// longpoll: one play of a song. Carries the top match in Song; other
// candidates for the same play (which may have a different artist or title)
// are in Alternatives.
type StreamCallbackMatch struct {
	RadioID    int64  `json:"radio_id"`
	Timestamp  string `json:"timestamp,omitempty"`
	PlayLength int    `json:"play_length,omitempty"`

	Song         StreamCallbackSong   `json:"-"`
	Alternatives []StreamCallbackSong `json:"-"`

	Extras      map[string]json.RawMessage `json:"-"`
	RawResponse json.RawMessage            `json:"-"`
}

// StreamCallbackNotification is the lifecycle-event variant of a stream
// callback (e.g. "stream stopped", "can't connect").
type StreamCallbackNotification struct {
	RadioID             int    `json:"radio_id"`
	StreamRunning       *bool  `json:"stream_running,omitempty"`
	NotificationCode    int    `json:"notification_code"`
	NotificationMessage string `json:"notification_message"`
	Time                int    `json:"-"` // outer `time` field (not nested under `notification`)

	Extras      map[string]json.RawMessage `json:"-"`
	RawResponse json.RawMessage            `json:"-"`
}

// StreamPlay is one stored play of a song on a stream: everything that the
// callback for it had, plus its ID and start time. PlayLength is 0 for streams
// with Callbacks: "before".
type StreamPlay struct {
	StreamCallbackMatch
	// PlayID is the ID of the play. It's the same in every request, so you can
	// use it as a key.
	PlayID string `json:"play_id"`
	// StartTime is when the play started, in seconds since 1970.
	// time.Unix(play.StartTime, 0) is the same as a time.Time.
	StartTime int64 `json:"start_time"`
}

// StreamPlaysPage is one page of stored plays.
type StreamPlaysPage struct {
	Plays []StreamPlay `json:"plays"`
	// NextCursor is the Cursor for the next page. It's empty on the last page.
	NextCursor string `json:"next_cursor"`

	Extras      map[string]json.RawMessage `json:"-"`
	RawResponse json.RawMessage            `json:"-"`
}

// StreamReportRow is one row of an airplay report: how often a song was
// played. RadioID and Date are set if the report is grouped by stream and by
// day.
type StreamReportRow struct {
	RadioID int    `json:"radio_id,omitempty"`
	Date    string `json:"date,omitempty"` // YYYY-MM-DD, in the time zone of the report
	Artist  string `json:"artist"`
	Title   string `json:"title"`
	Album   string `json:"album"`
	Label   string `json:"label"`
	ISRC    string `json:"isrc"`
	UPC     string `json:"upc"`
	AudioID *int   `json:"audio_id,omitempty"` // only for songs from your custom catalog
	Plays   int    `json:"plays"`
	// PlayLength is for how long the song was played in all of these plays
	// together, in seconds. Plays without a length count as 0, for example all
	// plays of streams with Callbacks: "before".
	PlayLength int `json:"play_length"`

	Extras      map[string]json.RawMessage `json:"-"`
	RawResponse json.RawMessage            `json:"-"`
}

// StreamReportFile is an airplay report as a CSV or Excel file.
type StreamReportFile struct {
	// Filename is a name for the file, for example
	// "audd-airplay-20261201-20261231.csv".
	Filename string
	Content  []byte
}

// String is the name and the size, so that a log doesn't get the whole file.
func (f StreamReportFile) String() string {
	return fmt.Sprintf("%s (%d bytes)", f.Filename, len(f.Content))
}

// LyricsResult is one entry in the findLyrics response array.
type LyricsResult struct {
	Artist    string `json:"artist"`
	Title     string `json:"title"`
	Lyrics    string `json:"lyrics,omitempty"`
	SongID    int    `json:"song_id,omitempty"`
	Media     string `json:"media,omitempty"`
	FullTitle string `json:"full_title,omitempty"`
	ArtistID  int    `json:"artist_id,omitempty"`
	SongLink  string `json:"song_link,omitempty"`

	Extras      map[string]json.RawMessage `json:"-"`
	RawResponse json.RawMessage            `json:"-"`
}

var lyricsKnownKeys = map[string]bool{
	"artist": true, "title": true, "lyrics": true, "song_id": true,
	"media": true, "full_title": true, "artist_id": true, "song_link": true,
}

func (l *LyricsResult) UnmarshalJSON(data []byte) error {
	raw, err := lenientUnmarshal(data, l)
	if err != nil {
		return err
	}
	l.Extras = extrasFromRaw(raw, lyricsKnownKeys)
	l.RawResponse = append(l.RawResponse[:0], data...)
	return nil
}

// AppleMusic, Spotify, Deezer, Napster, MusicBrainz UnmarshalJSON impls.

var appleMusicKnownKeys = map[string]bool{
	"artistName": true, "url": true, "durationInMillis": true, "name": true,
	"isrc": true, "albumName": true, "trackNumber": true, "composerName": true,
	"discNumber": true, "releaseDate": true,
}

func (a *AppleMusicMetadata) UnmarshalJSON(data []byte) error {
	raw, err := lenientUnmarshal(data, a)
	if err != nil {
		return err
	}
	a.Extras = extrasFromRaw(raw, appleMusicKnownKeys)
	a.RawResponse = append(a.RawResponse[:0], data...)
	return nil
}

var spotifyKnownKeys = map[string]bool{
	"id": true, "name": true, "duration_ms": true, "explicit": true,
	"popularity": true, "track_number": true, "type": true, "uri": true,
}

func (s *SpotifyMetadata) UnmarshalJSON(data []byte) error {
	raw, err := lenientUnmarshal(data, s)
	if err != nil {
		return err
	}
	s.Extras = extrasFromRaw(raw, spotifyKnownKeys)
	s.RawResponse = append(s.RawResponse[:0], data...)
	return nil
}

var deezerKnownKeys = map[string]bool{"id": true, "title": true, "duration": true, "link": true}

func (d *DeezerMetadata) UnmarshalJSON(data []byte) error {
	raw, err := lenientUnmarshal(data, d)
	if err != nil {
		return err
	}
	d.Extras = extrasFromRaw(raw, deezerKnownKeys)
	d.RawResponse = append(d.RawResponse[:0], data...)
	return nil
}

var napsterKnownKeys = map[string]bool{
	"id": true, "name": true, "isrc": true, "artistName": true, "albumName": true,
}

func (n *NapsterMetadata) UnmarshalJSON(data []byte) error {
	raw, err := lenientUnmarshal(data, n)
	if err != nil {
		return err
	}
	n.Extras = extrasFromRaw(raw, napsterKnownKeys)
	n.RawResponse = append(n.RawResponse[:0], data...)
	return nil
}

var musicBrainzKnownKeys = map[string]bool{"id": true, "score": true, "title": true, "length": true}

func (m *MusicBrainzEntry) UnmarshalJSON(data []byte) error {
	raw, err := lenientUnmarshal(data, m)
	if err != nil {
		return err
	}
	m.Extras = extrasFromRaw(raw, musicBrainzKnownKeys)
	m.RawResponse = append(m.RawResponse[:0], data...)
	return nil
}

var streamCallbackSongKnownKeys = map[string]bool{
	"audio_id": true, "artist": true, "title": true, "score": true, "album": true,
	"release_date": true, "label": true, "song_link": true,
	"isrc": true, "upc": true,
	"apple_music": true, "spotify": true, "deezer": true, "napster": true,
	"musicbrainz": true,
}

func (s *StreamCallbackSong) UnmarshalJSON(data []byte) error {
	raw, err := lenientUnmarshal(data, s)
	if err != nil {
		return err
	}
	s.Extras = extrasFromRaw(raw, streamCallbackSongKnownKeys)
	return nil
}

var streamCallbackMatchKnownKeys = map[string]bool{
	"radio_id": true, "timestamp": true, "play_length": true, "results": true,
}

var streamPlayKnownKeys = map[string]bool{"play_id": true, "start_time": true}

func (p *StreamPlay) UnmarshalJSON(data []byte) error {
	if !isObject(data) {
		return errors.New("audd: a play must be a JSON object") // null, too
	}
	match, _, err := parseMatch(data, data)
	if err != nil {
		return err
	}
	p.StreamCallbackMatch = *match
	p.Extras = extrasFromRaw(match.Extras, streamPlayKnownKeys)
	_, err = lenientUnmarshal(data, p)
	return err
}

var streamPlaysPageKnownKeys = map[string]bool{"plays": true, "next_cursor": true}

func (p *StreamPlaysPage) UnmarshalJSON(data []byte) error {
	raw, err := lenientUnmarshal(data, p)
	if err != nil {
		return err
	}
	p.Extras = extrasFromRaw(raw, streamPlaysPageKnownKeys)
	p.RawResponse = append(p.RawResponse[:0], data...)
	return nil
}

var streamReportRowKnownKeys = map[string]bool{
	"radio_id": true, "date": true, "artist": true, "title": true,
	"album": true, "label": true, "isrc": true, "upc": true,
	"audio_id": true, "plays": true, "play_length": true,
}

func (r *StreamReportRow) UnmarshalJSON(data []byte) error {
	raw, err := lenientUnmarshal(data, r)
	if err != nil {
		return err
	}
	r.Extras = extrasFromRaw(raw, streamReportRowKnownKeys)
	r.RawResponse = append(r.RawResponse[:0], data...)
	return nil
}

var streamCallbackNotificationKnownKeys = map[string]bool{
	"radio_id": true, "stream_running": true,
	"notification_code": true, "notification_message": true,
}

func (n *StreamCallbackNotification) UnmarshalJSON(data []byte) error {
	raw, err := lenientUnmarshal(data, n)
	if err != nil {
		return err
	}
	n.Extras = extrasFromRaw(raw, streamCallbackNotificationKnownKeys)
	n.RawResponse = append(n.RawResponse[:0], data...)
	return nil
}

var enterpriseChunkResultKnownKeys = map[string]bool{"songs": true, "offset": true}

func (r *EnterpriseChunkResult) UnmarshalJSON(data []byte) error {
	raw, err := lenientUnmarshal(data, r)
	if err != nil {
		return err
	}
	r.Extras = extrasFromRaw(raw, enterpriseChunkResultKnownKeys)
	r.RawResponse = append(r.RawResponse[:0], data...)
	return nil
}
