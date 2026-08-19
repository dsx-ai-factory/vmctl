package probe

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"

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
		return domain.ProbeObservation{Status: domain.ProbeUnavailable, Detail: "HTTP probe request is invalid"}
	}
	response, err := client.Do(request)
	if err != nil {
		return domain.ProbeObservation{Status: domain.ProbeUnhealthy, Detail: connectionReason(ctx, err)}
	}
	defer func() { _ = response.Body.Close() }()
	detail := "HTTP " + strconv.Itoa(response.StatusCode)
	if providerDetail := strings.TrimSpace(response.Header.Get("X-VM-Probe-Detail")); providerDetail != "" {
		detail += ": " + providerDetail
	}
	for _, status := range spec.SuccessStatuses {
		if response.StatusCode == status {
			return domain.ProbeObservation{Status: domain.ProbeHealthy, Detail: detail}
		}
	}
	return domain.ProbeObservation{Status: domain.ProbeUnhealthy, Detail: fmt.Sprintf("unexpected %s", detail)}
}
