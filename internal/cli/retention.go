package cli

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/joedursun/kanban/internal/kanban"
)

const day = 24 * time.Hour

// retention is the value of --event-retention. It takes a count of days such as 30d or a Go duration such as 12h.
type retention time.Duration

func (r *retention) String() string {
	d := time.Duration(*r)
	if d%day == 0 {
		return strconv.FormatInt(int64(d/day), 10) + "d"
	}
	return d.String()
}

func (r *retention) Set(v string) error {
	var d time.Duration
	var err error
	if n, ok := strings.CutSuffix(v, "d"); ok {
		var days uint64
		days, err = strconv.ParseUint(n, 10, 16)
		d = time.Duration(days) * day
	} else {
		d, err = time.ParseDuration(v)
	}
	if err != nil || d < 0 {
		return errors.New("want 0 or more days such as 30d, or a duration such as 12h")
	}
	*r = retention(d)
	return nil
}

func (r *retention) Type() string { return "duration" }

// retentionFlag adds --event-retention to cmd and stores its value in r.
func retentionFlag(cmd *cobra.Command, r *retention) {
	*r = retention(kanban.DefaultEventRetention)
	cmd.Flags().Var(r, "event-retention", "delete events older than this, checked at start and each hour (30d, 12h, or 0 to keep all)")
}

// startPrune starts the event prune of svc and writes each error to stderr. The caller calls stop before it closes svc.
func startPrune(cmd *cobra.Command, svc *kanban.Service, r retention) (stop func()) {
	return svc.StartPrune(cmd.Context(), time.Duration(r), func(err error) {
		fmt.Fprintf(cmd.ErrOrStderr(), "error: prune events: %s\n", err)
	})
}

// startArchive starts the archive loop of svc and writes each error to stderr, never to stdout.
// The caller calls stop before it closes svc.
func startArchive(cmd *cobra.Command, svc *kanban.Service) (stop func()) {
	return svc.StartArchive(cmd.Context(), func(err error) {
		fmt.Fprintf(cmd.ErrOrStderr(), "error: archive: %s\n", err)
	})
}
