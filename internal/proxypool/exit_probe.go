package proxypool

import (
	"context"
	"io"
	"net/http"
	"net/netip"
	"strings"
	"time"
)

// 保持单节点 8 秒的总预算，给只支持 HTTPS 的代理留出补探时间。
// 所有请求都复用该节点的 transport，绝不能回退到网关直连。
func probeExit(ctx context.Context, tr http.RoundTripper) ExitInfo {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	primary, stop := context.WithTimeout(ctx, 4*time.Second)
	info := fetchExitInfo(primary, tr)
	stop()
	if ip := publicExitIP(info.IP); ip != "" {
		info.IP = ip
		return info
	}

	// 两个 HTTPS 服务只提供 IP。出口随目标变化时，不能把某一次结果当作固定出口。
	client := &http.Client{
		Transport: tr,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	other := make(chan string, 1)
	go func() {
		other <- queryExitIP(ctx, client, "https://checkip.amazonaws.com/")
	}()
	ip := queryExitIP(ctx, client, "https://api.ipify.org/")
	if second := <-other; second != ip {
		ip = ""
	}
	return ExitInfo{At: time.Now(), IP: ip}
}

func queryExitIP(ctx context.Context, client *http.Client, endpoint string) string {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return ""
	}
	resp, err := client.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ""
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64))
	if err != nil || len(body) == 64 {
		return ""
	}
	return publicExitIP(string(body))
}

var sharedAddressSpace = netip.MustParsePrefix("100.64.0.0/10")

func publicExitIP(raw string) string {
	addr, err := netip.ParseAddr(strings.TrimSpace(raw))
	if err != nil || addr.Zone() != "" {
		return ""
	}
	addr = addr.Unmap()
	if !addr.IsGlobalUnicast() || addr.IsPrivate() || sharedAddressSpace.Contains(addr) {
		return ""
	}
	return addr.String()
}
