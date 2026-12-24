package web

import (
	"path/filepath"
	"strings"
)

// mediaTypes maps the extensions the panel can play inline to their kind and MIME type.
//
// The list is deliberately conservative: it only contains containers/codecs a browser can
// usually decode. Everything else stays a plain download link — offering a <video> tag for
// a format Chrome cannot decode would only show a black rectangle.
var mediaTypes = map[string]struct {
	kind string
	mime string
}{
	// video
	".mp4":  {"video", "video/mp4"},
	".m4v":  {"video", "video/mp4"},
	".webm": {"video", "video/webm"},
	".mov":  {"video", "video/quicktime"},
	".mkv":  {"video", "video/x-matroska"},
	".ts":   {"video", "video/mp2t"},
	// audio
	".mp3":  {"audio", "audio/mpeg"},
	".m4a":  {"audio", "audio/mp4"},
	".aac":  {"audio", "audio/aac"},
	".ogg":  {"audio", "audio/ogg"},
	".oga":  {"audio", "audio/ogg"},
	".opus": {"audio", "audio/ogg"},
	".flac": {"audio", "audio/flac"},
	".wav":  {"audio", "audio/wav"},
}

// MediaKind reports whether a file name is playable in the browser and returns
// "video", "audio" or "".
func MediaKind(name string) string {
	if t, ok := mediaTypes[strings.ToLower(filepath.Ext(name))]; ok {
		return t.kind
	}
	return ""
}

// ContentTypeFor returns the Content-Type to serve a file with. Media types get their
// exact MIME type so the browser's <video>/<audio> element can decode the stream; other
// files fall back to the standard library's extension table.
func ContentTypeFor(name string) string {
	ext := strings.ToLower(filepath.Ext(name))
	if t, ok := mediaTypes[ext]; ok {
		return t.mime
	}
	return ""
}
