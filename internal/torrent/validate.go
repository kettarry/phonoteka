// Package torrent checks the structure and piece counts of downloaded metainfo.
package torrent

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"math"
	"strconv"
)

const MaxSize = 16 << 20

var invalid = errors.New("Источник вернул повреждённый .torrent.")

type parser struct {
	data  []byte
	nodes int
}

func (p *parser) value(depth int) (any, error) {
	if len(p.data) == 0 || depth > 64 || p.nodes >= 1<<20 {
		return nil, invalid
	}
	p.nodes++
	tag := p.data[0]
	if tag == 'd' || tag == 'l' {
		p.data = p.data[1:]
		var list []any
		var dict map[string]any
		if tag == 'd' {
			dict = make(map[string]any)
		}
		for len(p.data) > 0 && p.data[0] != 'e' {
			child, err := p.value(depth + 1)
			if err != nil {
				return nil, err
			}
			if tag == 'l' {
				list = append(list, child)
				continue
			}
			raw, ok := child.([]byte)
			if !ok {
				return nil, invalid
			}
			key := string(raw)
			if _, exists := dict[key]; exists {
				return nil, invalid
			}
			dict[key], err = p.value(depth + 1)
			if err != nil {
				return nil, err
			}
		}
		if len(p.data) == 0 {
			return nil, invalid
		}
		p.data = p.data[1:]
		if tag == 'd' {
			return dict, nil
		}
		return list, nil
	}
	if tag == 'i' {
		end := bytes.IndexByte(p.data, 'e')
		if end < 2 || end > 21 {
			return nil, invalid
		}
		raw := string(p.data[1:end])
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || strconv.FormatInt(v, 10) != raw {
			return nil, invalid
		}
		p.data = p.data[end+1:]
		return v, nil
	}
	end := bytes.IndexByte(p.data[:min(len(p.data), 12)], ':')
	if end <= 0 {
		return nil, invalid
	}
	raw := string(p.data[:end])
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 || strconv.Itoa(n) != raw || n > len(p.data)-end-1 {
		return nil, invalid
	}
	result := p.data[end+1 : end+1+n]
	p.data = p.data[end+1+n:]
	return result, nil
}
func length(node any) (int64, bool) {
	dict, _ := node.(map[string]any)
	n, ok := dict["length"].(int64)
	return n, ok && n >= 0
}
func tree(node any, root bool, piece int64, layers map[string]any, verified map[string]int64) bool {
	d, ok := node.(map[string]any)
	if !ok || len(d) == 0 {
		return false
	}
	for k, child := range d {
		if k == "" {
			n, ok := length(child)
			if root || len(d) != 1 || !ok {
				return false
			}
			props := child.(map[string]any)
			hash, exists := props["pieces root"]
			if n == 0 {
				return !exists
			}
			rootHash, ok := hash.([]byte)
			if !ok || len(rootHash) != sha256.Size {
				return false
			}
			if n <= piece {
				return true
			}
			count := 1 + (n-1)/piece
			key := string(rootHash)
			if prior, ok := verified[key]; ok {
				return prior == count
			}
			layer, ok := layers[key].([]byte)
			if !ok || len(layer)%sha256.Size != 0 || count != int64(len(layer)/sha256.Size) || layerRoot(layer, piece) != [32]byte(rootHash) {
				return false
			}
			verified[key] = count
			return true
		}
		if !tree(child, false, piece, layers, verified) {
			return false
		}
	}
	return true
}

// Fold piece hashes up to the file root, padding to a power of two as in BEP 52.
func layerRoot(layer []byte, piece int64) [sha256.Size]byte {
	var padding [sha256.Size]byte
	pair := func(a, b [sha256.Size]byte) [sha256.Size]byte {
		var block [2 * sha256.Size]byte
		copy(block[:], a[:])
		copy(block[sha256.Size:], b[:])
		return sha256.Sum256(block[:])
	}
	for size := piece; size > 16384; size /= 2 {
		padding = pair(padding, padding)
	}
	nodes := make([][sha256.Size]byte, len(layer)/sha256.Size)
	for i := range nodes {
		copy(nodes[i][:], layer[i*sha256.Size:])
	}
	for len(nodes) > 1 {
		for i := 0; i < len(nodes); i += 2 {
			next := padding
			if i+1 < len(nodes) {
				next = nodes[i+1]
			}
			nodes[i/2] = pair(nodes[i], next)
		}
		nodes = nodes[:(len(nodes)+1)/2]
		padding = pair(padding, padding)
	}
	return nodes[0]
}
func Validate(data []byte) error {
	if len(data) > MaxSize {
		return invalid
	}
	if bytes.HasPrefix(bytes.TrimSpace(data), []byte("<")) {
		return errors.New("Источник вернул страницу сайта вместо .torrent. Проверьте вход в трекер.")
	}
	if bytes.HasPrefix(bytes.TrimSpace(data), []byte("magnet:")) {
		return errors.New("Источник предлагает только magnet-ссылку.")
	}
	p := parser{data: data}
	node, err := p.value(0)
	if err != nil || len(p.data) != 0 {
		return invalid
	}
	meta, _ := node.(map[string]any)
	info, _ := meta["info"].(map[string]any)
	name, _ := info["name"].([]byte)
	piece, _ := info["piece length"].(int64)
	if len(name) == 0 || piece <= 0 {
		return invalid
	}
	if version, exists := info["meta version"]; exists {
		layers, ok := meta["piece layers"].(map[string]any)
		if version != int64(2) || piece < 16384 || piece&(piece-1) != 0 || !ok && meta["piece layers"] != nil {
			return invalid
		}
		verified := make(map[string]int64)
		if !tree(info["file tree"], true, piece, layers, verified) || len(verified) != len(layers) {
			return invalid
		}
		if _, hybrid := info["pieces"]; !hybrid {
			return nil
		}
	}
	var total int64
	if files, exists := info["files"]; exists {
		list, ok := files.([]any)
		if !ok || len(list) == 0 {
			return invalid
		}
		for _, f := range list {
			n, ok := length(f)
			if !ok || n > math.MaxInt64-total {
				return invalid
			}
			total += n
			dict, _ := f.(map[string]any)
			path, _ := dict["path"].([]any)
			if len(path) == 0 {
				return invalid
			}
			for _, part := range path {
				b, _ := part.([]byte)
				if len(b) == 0 {
					return invalid
				}
			}
		}
	} else {
		var ok bool
		total, ok = length(info)
		if !ok {
			return invalid
		}
	}
	pieces, ok := info["pieces"].([]byte)
	count := total / piece
	if total%piece != 0 {
		count++
	}
	if !ok || len(pieces)%20 != 0 || int64(len(pieces)/20) != count {
		return invalid
	}
	return nil
}
