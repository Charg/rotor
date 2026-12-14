// Package touches matches the touches globs of tickets and jobs: slash-separated paths relative
// to the repository, where a whole segment ** matches any number of segments. It imports no rotor
// package, so any package may use it.
package touches

import (
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
)

// globChars are the characters that make a touches entry a glob rather than a plain path.
const globChars = `*?[\`

// Overlap reports whether two touches globs can name the same path. Globs are slash-separated
// paths relative to the repository; a segment may use *, ? and [classes] as in path.Match, and a
// whole segment ** matches any number of segments, none included. A glob whose last segment is a
// plain name may be a directory, so it also covers everything under it: "internal/ticket" overlaps
// "internal/ticket/lock.go", but "docs/*.md" covers only the files it matches.
//
// A bracket class matched against another class is taken to overlap: the answer errs towards
// keeping two tickets apart.
func Overlap(a, b string) bool {
	sa, sb := segments(a), segments(b)
	memo := map[[2]int]bool{}
	var ov func(i, j int) bool
	ov = func(i, j int) bool {
		key := [2]int{i, j}
		if v, ok := memo[key]; ok {
			return v
		}
		var r bool
		switch {
		case i == len(sa) && j == len(sb):
			r = true
		case i < len(sa) && sa[i] == "**":
			r = ov(i+1, j) || (j < len(sb) && ov(i, j+1))
		case j < len(sb) && sb[j] == "**":
			r = ov(i, j+1) || (i < len(sa) && ov(i+1, j))
		case i == len(sa) || j == len(sb):
			r = false
		default:
			r = segmentOverlap(sa[i], sb[j]) && ov(i+1, j+1)
		}
		memo[key] = r
		return r
	}
	return ov(0, 0)
}

// segments splits a glob into path segments. If the last one is a plain name it appends **, so the
// glob covers what lies under it.
func segments(glob string) []string {
	var out []string
	for s := range strings.SplitSeq(strings.Trim(path.Clean("/"+glob), "/"), "/") {
		if s != "" {
			out = append(out, s)
		}
	}
	if len(out) == 0 || !strings.ContainsAny(out[len(out)-1], globChars) {
		out = append(out, "**")
	}
	return out
}

// token is one element of a segment glob: a literal rune, ?, * or a [class].
type token struct {
	kind  byte // 'l' literal, '?', '*', '['
	lit   rune
	class string // the whole [...] for path.Match
}

func tokenize(seg string) []token {
	var out []token
	rs := []rune(seg)
	for i := 0; i < len(rs); i++ {
		switch rs[i] {
		case '*':
			if len(out) == 0 || out[len(out)-1].kind != '*' {
				out = append(out, token{kind: '*'})
			}
		case '?':
			out = append(out, token{kind: '?'})
		case '\\':
			if i+1 < len(rs) {
				i++
			}
			out = append(out, token{kind: 'l', lit: rs[i]})
		case '[':
			end := -1
			for j := i + 1; j < len(rs); j++ {
				if rs[j] == ']' && j > i+1 {
					end = j
					break
				}
			}
			if end < 0 { // unterminated: a literal [
				out = append(out, token{kind: 'l', lit: '['})
				continue
			}
			out = append(out, token{kind: '[', class: string(rs[i : end+1])})
			i = end
		default:
			out = append(out, token{kind: 'l', lit: rs[i]})
		}
	}
	return out
}

// segmentOverlap reports whether two single-segment globs match a common name.
func segmentOverlap(a, b string) bool {
	ta, tb := tokenize(a), tokenize(b)
	memo := map[[2]int]bool{}
	var ov func(i, j int) bool
	ov = func(i, j int) bool {
		key := [2]int{i, j}
		if v, ok := memo[key]; ok {
			return v
		}
		var r bool
		switch {
		case i == len(ta) && j == len(tb):
			r = true
		case i < len(ta) && ta[i].kind == '*':
			r = ov(i+1, j) || (j < len(tb) && ov(i, j+1))
		case j < len(tb) && tb[j].kind == '*':
			r = ov(i, j+1) || (i < len(ta) && ov(i+1, j))
		case i == len(ta) || j == len(tb):
			r = false
		default:
			r = charOverlap(ta[i], tb[j]) && ov(i+1, j+1)
		}
		memo[key] = r
		return r
	}
	return ov(0, 0)
}

// charOverlap reports whether two single-character tokens match a common character.
func charOverlap(a, b token) bool {
	switch {
	case a.kind == '?' || b.kind == '?':
		return true
	case a.kind == 'l' && b.kind == 'l':
		return a.lit == b.lit
	case a.kind == '[' && b.kind == 'l':
		return classMatch(a.class, b.lit)
	case a.kind == 'l' && b.kind == '[':
		return classMatch(b.class, a.lit)
	default: // two classes
		return true
	}
}

func classMatch(class string, r rune) bool {
	ok, err := path.Match(class, string(r))
	return ok || err != nil // a malformed class can't rule anything out
}

// Match reports whether the touches glob covers file, a slash-separated file path relative to the
// repository. The glob reads as in Overlap: a whole segment ** matches any number of segments, and
// a glob whose last segment is a plain name also covers everything under it. file is literal: its
// *, ? and [ are plain characters.
func Match(glob, file string) bool {
	sg := segments(glob)
	var sp []string
	for s := range strings.SplitSeq(file, "/") {
		if s != "" && s != "." {
			sp = append(sp, s)
		}
	}
	memo := map[[2]int]bool{}
	var m func(i, j int) bool
	m = func(i, j int) bool {
		key := [2]int{i, j}
		if v, ok := memo[key]; ok {
			return v
		}
		var r bool
		switch {
		case i == len(sg):
			r = j == len(sp)
		case sg[i] == "**":
			r = m(i+1, j) || (j < len(sp) && m(i, j+1))
		case j == len(sp):
			r = false
		default:
			ok, err := path.Match(sg[i], sp[j])
			r = ok && err == nil && m(i+1, j+1)
		}
		memo[key] = r
		return r
	}
	return m(0, 0)
}

// Covered reports whether the touches entry is covered by the shared globs: entry is a plain path
// (no glob characters) that a shared glob matches (Match), or it is exactly one of the shared
// globs. A broader entry (a glob over more than the shared paths) is not covered: it still claims
// paths the shared globs don't.
func Covered(entry string, shared []string) bool {
	if slices.Contains(shared, entry) {
		return true
	}
	if strings.ContainsAny(entry, globChars) {
		return false
	}
	return slices.ContainsFunc(shared, func(g string) bool { return Match(g, entry) })
}

// Valid reports why glob is not a usable touches glob: empty, or a segment path.Match rejects.
func Valid(glob string) error {
	if strings.TrimSpace(glob) == "" {
		return errors.New("empty glob")
	}
	for s := range strings.SplitSeq(glob, "/") {
		if _, err := path.Match(s, ""); err != nil {
			return fmt.Errorf("%q: %w", s, err)
		}
	}
	return nil
}

// Outside returns the files no glob in touches covers (Match), in order.
func Outside(touches, files []string) []string {
	var out []string
	for _, p := range files {
		covered := false
		for _, g := range touches {
			if Match(g, p) {
				covered = true
				break
			}
		}
		if !covered {
			out = append(out, p)
		}
	}
	return out
}
