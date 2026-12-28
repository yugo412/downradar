package httpapi

import (
	"context"
	"net/http"
	"os"
	"time"

	"downradar.info/backend/internal/healthcheck"
)

// staffHealthcheck runs the three checks the tools page shows. It is a POST
// because one of them delivers mail: opening or reloading the page must not
// send anything, only a button does.
func (h *handlers) staffHealthcheck(w http.ResponseWriter, r *http.Request) {
	// The mailer bounds each conversation on its own, but a page someone is
	// waiting on does not get to wait much longer than this either.
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()

	user := h.user(r)
	envCheck, variables := healthcheck.EnvCheck(os.LookupEnv)

	writeJSON(w, http.StatusOK, healthcheck.Report{
		RanAt: time.Now().UTC(),
		Checks: []healthcheck.Check{
			healthcheck.SMTPCheck(ctx, h.healthMailer, user.Email, user.Name),
			healthcheck.RedisCheck(ctx, h.healthRedis),
			envCheck,
		},
		Variables: variables,
	})
}
