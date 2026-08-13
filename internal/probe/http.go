package probe

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"

	"github.com/awrenn/vm/internal/domain"
)

type HTTPProvider struct{ Dialer Dialer }

func (p HTTPProvider) Check(ctx context.Context, machine domain.Machine, spec domain.ProbeSpec) domain.ProbeObservation {
	transport := &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return p.Dialer.DialContext(ctx, machine.VsockCID, spec.Port)
		},
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{
		Transport:     transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	request, err := http.NewRequestWithContext(ctx, spec.Method, "http://vm"+spec.Path, nil)
	if err != nil {
		return domain.ProbeObservation{Status: domain.ProbeUnavailable, Detail: err.Error()}
	}
	response, err := client.Do(request)
	if err != nil {
		return domain.ProbeObservation{Status: domain.ProbeUnhealthy, Detail: err.Error()}
	}
	defer response.Body.Close()
	body, readErr := io.ReadAll(io.LimitReader(response.Body, maxDetail+1))
	if readErr != nil {
		return domain.ProbeObservation{Status: domain.ProbeUnhealthy, Detail: readErr.Error()}
	}
	detail := "HTTP " + strconv.Itoa(response.StatusCode)
	if len(body) != 0 {
		detail += ": " + bounded(string(body))
	}
	for _, status := range spec.SuccessStatuses {
		if response.StatusCode == status {
			return domain.ProbeObservation{Status: domain.ProbeHealthy, Detail: detail}
		}
	}
	return domain.ProbeObservation{Status: domain.ProbeUnhealthy, Detail: fmt.Sprintf("unexpected %s", detail)}
}
