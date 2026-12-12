package main

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Batch links, like IDM's "Add batch download": one address with a range in square
// brackets becomes a numbered series.
//
//	https://site/photos/img[001-120].jpg  → img001.jpg … img120.jpg (zero padding kept)
//	https://site/part[a-f].rar            → parta.rar … partf.rar
//	https://site/s[1-3]/e[01-10].mp4      → every combination (30 links)
//
// Only "[digits-digits]" and "[letter-letter]" count, so ordinary URLs with brackets
// (query keys like filter[0]=x, IPv6 hosts) are left alone.
var batchRe = regexp.MustCompile(`\[(\d{1,9})-(\d{1,9})\]|\[([a-zA-Z])-([a-zA-Z])\]`)

const maxBatch = 10000

var errBatchTooBig = fmt.Errorf("That pattern makes more than %d links. Use a smaller range.", maxBatch)

func HasBatchPattern(u string) bool { return batchRe.MatchString(u) }

// ExpandBatch returns the links a pattern stands for (the link itself if it has none).
func ExpandBatch(u string) ([]string, error) {
	loc := batchRe.FindStringSubmatchIndex(u)
	if loc == nil {
		return []string{u}, nil
	}
	head, tail := u[:loc[0]], u[loc[1]:]
	var items []string
	if loc[2] >= 0 { // numbers
		as, bs := u[loc[2]:loc[3]], u[loc[4]:loc[5]]
		a, _ := strconv.Atoi(as)
		b, _ := strconv.Atoi(bs)
		width := 0
		if (len(as) > 1 && as[0] == '0') || (len(bs) > 1 && bs[0] == '0') {
			width = max(len(as), len(bs))
		}
		step := 1
		if b < a {
			step = -1
		}
		if n := (b-a)*step + 1; n > maxBatch {
			return nil, errBatchTooBig
		}
		for i := a; ; i += step {
			items = append(items, fmt.Sprintf("%0*d", width, i))
			if i == b {
				break
			}
		}
	} else { // letters
		a, b := u[loc[6]], u[loc[8]]
		if (a >= 'a') != (b >= 'a') {
			return nil, errors.New("Use the same case on both sides of a letter range, like [a-z].")
		}
		step := 1
		if b < a {
			step = -1
		}
		for c := int(a); ; c += step {
			items = append(items, string(rune(c)))
			if c == int(b) {
				break
			}
		}
	}
	rest, err := ExpandBatch(tail)
	if err != nil {
		return nil, err
	}
	if len(items)*len(rest) > maxBatch {
		return nil, errBatchTooBig
	}
	out := make([]string, 0, len(items)*len(rest))
	for _, it := range items {
		for _, r := range rest {
			out = append(out, head+it+r)
		}
	}
	return out, nil
}

// expandLinks expands every batch pattern in a list of pasted links.
func expandLinks(urls []string) ([]string, error) {
	var out []string
	for _, u := range urls {
		u = strings.TrimSpace(u)
		ex, err := ExpandBatch(u)
		if err != nil {
			return nil, err
		}
		out = append(out, ex...)
		if len(out) > maxBatch {
			return nil, errBatchTooBig
		}
	}
	return out, nil
}
