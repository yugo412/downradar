// Package checks holds the kinds a monitor component can be checked with. A new
// kind implements Checker and registers itself; the monitor runner, tables and
// pages do not change.
package checks

import (
	"context"
	"time"

	"downradar.info/backend/internal/adapters"
)

const KindHTTP = "http"

// Target is what one check needs to know: the address, the request the owner
// configured and the optional timeout.
type Target struct {
	URL          string
	TimeoutMS    int
	Method       string
	Headers      map[string]string
	AuthType     string
	AuthUsername string
	AuthPassword string
	AuthToken    string
	Body         string
	BodyType     string
}

// Result is what a check found. OK is true when the check reached the target
// and got an answer, even if that answer says the service is down; Error is
// the safe message for a check that could not run to an answer.
type Result struct {
	Status     adapters.Health
	OK         bool
	HTTPStatus int
	Duration   time.Duration
	Error      string
}

// Checker is one kind of check.
type Checker interface {
	Kind() string
	Check(ctx context.Context, target Target) Result
}

// Registry maps a check kind name to the implementation that runs it.
type Registry struct {
	kinds map[string]Checker
}

func NewRegistry(checkers ...Checker) *Registry {
	r := &Registry{kinds: make(map[string]Checker, len(checkers))}
	for _, checker := range checkers {
		if checker != nil {
			r.Register(checker)
		}
	}
	return r
}

func (r *Registry) Register(checker Checker) {
	r.kinds[checker.Kind()] = checker
}

func (r *Registry) Get(kind string) (Checker, bool) {
	checker, ok := r.kinds[kind]
	return checker, ok
}
