package wireguard

import "time"

func timeFromUnix(seconds int64) time.Time { return time.Unix(seconds, 0).UTC() }
