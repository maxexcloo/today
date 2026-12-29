package stremio

import (
	"bytes"
	"compress/zlib"
	"encoding/base64"
	"io"
	"slices"
	"strconv"
	"strings"
)

const mostWatched = 64 << 10 // Of a show's watched episodes, in bytes of eight each.

// watchedAmong are those of a show's videos that were watched, given in Stremio's order, or false when that can't be
// told. Its library has them as the last one watched, how many videos there were up to that one and a bit for each,
// as in tt2934286:1:5:5:eJyTZwAAAEAAIA==. Going by the one named keeps them right when videos before it come or go.
func watchedAmong(field string, videos []string) (watched []string, ok bool) {
	parts := strings.Split(field, ":")
	if len(parts) < 3 {
		return nil, false
	}
	last := len(parts) - 1
	count, err := strconv.Atoi(parts[last-1])
	at := slices.Index(videos, strings.Join(parts[:last-1], ":"))
	if err != nil || at < 0 {
		return nil, false
	}
	packed, err := base64.StdEncoding.DecodeString(parts[last])
	if err != nil {
		return nil, false
	}
	unpacked, err := zlib.NewReader(bytes.NewReader(packed))
	if err != nil {
		return nil, false
	}
	bits, err := io.ReadAll(io.LimitReader(unpacked, mostWatched))
	if err != nil {
		return nil, false
	}
	for n, id := range videos {
		if bit := n + count - at - 1; bit >= 0 && bit/8 < len(bits) && bits[bit/8]>>(bit%8)&1 == 1 {
			watched = append(watched, id)
		}
	}
	return watched, true
}
