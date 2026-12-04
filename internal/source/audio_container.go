package source

import (
	"archive/zip"
	"context"
	"encoding/binary"
	"io"
)

// Check the final directory and the offsets of the compressed entries without
// decompressing an untrusted, potentially multi-gigabyte audiobook.
func validBookZIP(ctx context.Context, r io.ReaderAt, size int64) bool {
	archive, err := zip.NewReader(r, size)
	if err != nil {
		return false
	}
	hasData := false
	for _, entry := range archive.File {
		if ctx.Err() != nil {
			return false
		}
		offset, err := entry.DataOffset()
		if err != nil || offset < 0 || offset > size || entry.CompressedSize64 > uint64(size-offset) {
			return false
		}
		hasData = hasData || !entry.FileInfo().IsDir() && entry.UncompressedSize64 > 0
	}
	return hasData
}

type mp4Box struct {
	kind         string
	payload, end int64
}

// ISO BMFF sizes include the header. A size of 1 introduces a 64-bit size;
// 0 consumes the rest of the container.
func readBox(r io.ReaderAt, start, end int64, allowOpenEnd bool) (mp4Box, bool) {
	var header [16]byte
	if end-start < 8 {
		return mp4Box{}, false
	}
	if _, err := r.ReadAt(header[:8], start); err != nil {
		return mp4Box{}, false
	}
	size := uint64(binary.BigEndian.Uint32(header[:4]))
	headerSize := int64(8)
	switch size {
	case 0:
		if !allowOpenEnd {
			return mp4Box{}, false
		}
		size = uint64(end - start)
	case 1:
		if end-start < 16 {
			return mp4Box{}, false
		}
		if _, err := r.ReadAt(header[8:], start+8); err != nil {
			return mp4Box{}, false
		}
		size = binary.BigEndian.Uint64(header[8:])
		headerSize = 16
	}
	if size < uint64(headerSize) || size > uint64(end-start) {
		return mp4Box{}, false
	}
	return mp4Box{string(header[4:8]), start + headerSize, start + int64(size)}, true
}

func validM4B(ctx context.Context, r io.ReaderAt, size int64, knownLength bool) bool {
	var hasType, hasMovie, hasData bool
	for pos := int64(0); pos < size; {
		if ctx.Err() != nil {
			return false
		}
		box, ok := readBox(r, pos, size, knownLength)
		if !ok {
			return false
		}
		switch box.kind {
		case "ftyp":
			hasType = pos == 0 && box.end-box.payload >= 8
		case "moov":
			hasMovie = validMovie(ctx, r, box)
			if !hasMovie {
				return false
			}
		case "mdat":
			hasData = hasData || box.end > box.payload
		}
		pos = box.end
	}
	return hasType && hasMovie && hasData
}

// A movie has a movie header and at least one track. Validate every child
// boundary so a truncated moov cannot masquerade as an intact top-level box.
func validMovie(ctx context.Context, r io.ReaderAt, movie mp4Box) bool {
	var header, track bool
	for pos := movie.payload; pos < movie.end; {
		if ctx.Err() != nil {
			return false
		}
		child, ok := readBox(r, pos, movie.end, true)
		if !ok {
			return false
		}
		switch child.kind {
		case "mvhd":
			header = child.end-child.payload >= 100 // Minimum version-0 movie header.
		case "trak":
			track = track || child.end-child.payload >= 8
		}
		pos = child.end
	}
	return header && track
}
