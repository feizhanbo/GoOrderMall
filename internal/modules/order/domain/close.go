package domain

import "time"

func Recoverable(reason, phase string, paid, deadline time.Time, winner, held bool) bool {
	return reason == "TIMEOUT" && phase == "NONE" && winner && held && !paid.IsZero() && paid.Before(deadline)
}
func Due(now, deadline time.Time) bool { return !deadline.IsZero() && !now.Before(deadline) }
