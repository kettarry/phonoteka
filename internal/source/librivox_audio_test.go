package source

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"io"
	"net/http"
	"os"
	"testing"
)

func TestLibriVoxWriteAudioChecksArchiveAndRedirect(t *testing.T) {
	const book = "https://archive.org/download/sample/book.zip"
	var zipped bytes.Buffer
	archive := zip.NewWriter(&zipped)
	entry, err := archive.Create("book.mp3")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(entry, "audio"); err != nil {
		t.Fatal(err)
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	payload := zipped.String()
	box := func(kind, body string) string {
		var header [4]byte
		binary.BigEndian.PutUint32(header[:], uint32(8+len(body)))
		return string(header[:]) + kind + body
	}
	ftyp := box("ftyp", "M4B "+string(make([]byte, 4)))
	moov := box("moov", box("mvhd", string(make([]byte, 100)))+box("trak", box("mdia", "")))
	mdat := box("mdat", "audio")
	for _, tc := range []struct {
		name, start, target, body string
		success                   bool
		calls                     int
	}{
		{"archive mirror", book, "https://dn.archive.org/mirror/book.zip", payload, true, 2},
		{"external mirror", book, "https://example.net/book.zip", payload, false, 1},
		{"insecure redirect", book, "http://archive.org/book.zip", payload, false, 1},
		{"external start", "https://example.net/book.zip", "", payload, false, 0},
		{"unsupported extension", "https://archive.org/sample.html", "", payload, false, 0},
		{"site error", book, "", "<html>not available</html>", false, 1},
		{"M4B audio", "https://archive.org/sample.m4b", "", ftyp + moov + mdat, true, 1},
		{"ZIP without final directory", book, "", payload[:len(payload)-12], false, 1},
		{"M4B without tracks", "https://archive.org/sample.m4b", "", ftyp + box("moov", "") + mdat, false, 1},
		{"M4B without media", "https://archive.org/sample.m4b", "", ftyp + moov, false, 1},
		{"M4B with short payload", "https://archive.org/sample.m4b", "", ftyp + moov + mdat[:len(mdat)-1], false, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := NewLibriVox()
			calls := 0
			a.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
				calls++
				if calls == 1 && tc.target != "" {
					res := response("")
					res.StatusCode = 302
					res.Header.Set("Location", tc.target)
					return res, nil
				}
				res := response(tc.body)
				res.ContentLength = -1
				return res, nil
			})
			file, err := os.CreateTemp(t.TempDir(), "audio-*")
			if err != nil {
				t.Fatal(err)
			}
			defer file.Close()
			err = a.WriteAudio(t.Context(), tc.start, file)
			data, readErr := os.ReadFile(file.Name())
			if readErr != nil {
				t.Fatal(readErr)
			}
			if (err == nil) != tc.success || calls != tc.calls || tc.success && string(data) != tc.body {
				t.Fatalf("error %v, calls %d, bytes %d", err, calls, len(data))
			}
		})
	}
}
