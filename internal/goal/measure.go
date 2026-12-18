package goal

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// MeasureFile is goal slug's measure history, one Point per line, under the project's data
// directory data. The measure runner (internal/director) appends to it (AppendMeasure).
func MeasureFile(data, slug string) string {
	return filepath.Join(data, StateDir, slug, "measure.jsonl")
}

// Point is one run of a goal's measure. Total is 0 for a measure that prints a bare number. A run
// that failed has Err and no usable value.
type Point struct {
	TS time.Time `json:"ts"`
	// Head is the commit the measure ran at: the measure repo's default branch's head.
	Head    string  `json:"head,omitempty"`
	Passing float64 `json:"passing"`
	Total   float64 `json:"total,omitempty"`
	Err     string  `json:"err,omitempty"`
}

func (p Point) String() string {
	if p.Total == 0 {
		return strconv.FormatFloat(p.Passing, 'f', -1, 64)
	}
	return strconv.FormatFloat(p.Passing, 'f', -1, 64) + "/" + strconv.FormatFloat(p.Total, 'f', -1, 64)
}

// LastMeasure returns goal slug's last usable measure point (no Err); ok is false when there is
// none.
func LastMeasure(data, slug string) (p Point, ok bool, err error) {
	pts, err := Measures(data, slug)
	for _, q := range pts {
		if q.Err == "" {
			p, ok = q, true
		}
	}
	return p, ok, err
}

// Measures returns goal slug's measure history, oldest first, err points included; none when it
// has never been measured.
func Measures(data, slug string) ([]Point, error) {
	b, err := os.ReadFile(MeasureFile(data, slug))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Point
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(nil, len(b)+1) // a line may be as long as the file
	for n := 1; sc.Scan(); n++ {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var q Point
		if err := json.Unmarshal(line, &q); err != nil {
			return nil, fmt.Errorf("%s:%d: %w", MeasureFile(data, slug), n, err)
		}
		out = append(out, q)
	}
	return out, sc.Err()
}

// AppendMeasure appends p to goal slug's measure history (MeasureFile), one JSON line.
func AppendMeasure(data, slug string, p Point) error {
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	path := MeasureFile(data, slug)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	_, err = f.Write(append(b, '\n'))
	return errors.Join(err, f.Close())
}

// Met reports whether p meets done_when expr: a comparison (==, !=, >=, <=, >, <) of two products
// of numbers, passing and total, such as "passing == total" or "passing >= 0.95 * total".
func Met(expr string, p Point) (bool, error) {
	for _, op := range []string{"==", "!=", ">=", "<=", ">", "<"} {
		l, r, found := strings.Cut(expr, op)
		if !found {
			continue
		}
		a, err := product(l, p)
		if err != nil {
			return false, err
		}
		b, err := product(r, p)
		if err != nil {
			return false, err
		}
		switch op {
		case "==":
			return a == b, nil
		case "!=":
			return a != b, nil
		case ">=":
			return a >= b, nil
		case "<=":
			return a <= b, nil
		case ">":
			return a > b, nil
		default:
			return a < b, nil
		}
	}
	return false, fmt.Errorf("%q is not a comparison of passing and total (e.g. passing == total)", expr)
}

// product evaluates "f * f * ...", each f a number, passing or total.
func product(s string, p Point) (float64, error) {
	v := 1.0
	for f := range strings.SplitSeq(s, "*") {
		switch f = strings.TrimSpace(f); f {
		case "passing":
			v *= p.Passing
		case "total":
			v *= p.Total
		case "":
			return 0, fmt.Errorf("%q: missing a term", s)
		default:
			n, err := strconv.ParseFloat(f, 64)
			if err != nil {
				return 0, fmt.Errorf("%q: want a number, passing or total", f)
			}
			v *= n
		}
	}
	return v, nil
}
