package ship

import (
	"errors"
	"strings"
	"time"
)

// ErrDelivering: a delivery try is under way, so a redelivery can't replace it yet.
var ErrDelivering = errors.New("a delivery is under way")

// RequestBuild asks for a build of sha (the default branch's head when "") on the reconciler's
// next pass, even of a commit whose build failed before (rotor ship, the board's rebuild key).
// It replaces an earlier request and logs it; it builds nothing itself.
func RequestBuild(data, repo, sha string, now time.Time) error {
	if _, err := Update(data, repo, func(r *Record) error {
		r.Request = &Request{SHA: sha, At: now.UTC()}
		return nil
	}); err != nil {
		return err
	}
	what := "the head"
	if sha != "" {
		what = short(sha)
	}
	return Log(data, repo, "build of "+what+" requested")
}

// Redeliver queues the delivery of a kept build (the newest when sha is "", else the one sha
// names, a prefix of at least 4 characters) for the reconciler's next pass, replacing the
// pending one and its retries (rotor ship deliver, the board's redeliver key). It returns the
// build's sha. A sha rotor doesn't keep is ErrNotKept, naming the kept ones (NotKept); a delivery
// try under way is ErrDelivering.
func Redeliver(data, repo, sha string) (string, error) {
	var got string
	_, err := Update(data, repo, func(r *Record) error {
		b, ok := keptBuild(*r, sha)
		if !ok {
			if sha == "" {
				sha = "the newest build"
			}
			return NotKept(*r, sha)
		}
		if r.Delivering() {
			return ErrDelivering
		}
		got = b.SHA
		r.Delivery = &Delivery{SHA: b.SHA}
		return nil
	})
	if err != nil {
		return "", err
	}
	return got, Log(data, repo, "redelivery of "+short(got)+" requested")
}

// keptBuild is the newest kept build when sha is "", else the one whose sha starts with sha.
func keptBuild(r Record, sha string) (Kept, bool) {
	if sha == "" {
		if len(r.Builds) == 0 {
			return Kept{}, false
		}
		return r.Builds[0], true
	}
	if len(sha) < 4 {
		return Kept{}, false
	}
	for _, b := range r.Builds {
		if strings.HasPrefix(b.SHA, sha) {
			return b, true
		}
	}
	return Kept{}, false
}
