//go:build relaytrial

// relay-check accepts the owner's invite on stdin only. Never send it to a
// discovered address, print it or follow HTTP redirects.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"lanremote/internal/diag"
	"lanremote/internal/host"
	"lanremote/internal/pairing"
	"net/http"
	"os"
	"strings"
	"time"
)

func run(args []string, in io.Reader, out io.Writer) error {
	if len(args) == 3 && args[1] == "--device" && args[2] != "" && (args[0] == "proxy" || args[0] == "version") {
		s, err := diag.ReadPeersSnapshot(diag.ServicePeersSnapshotPath())
		if err != nil || time.Since(s.UpdatedAt) > 2*time.Minute || s.UpdatedAt.After(time.Now().Add(10*time.Second)) {
			return fmt.Errorf("本机邻桌设备记录不可用")
		}
		var peers []diag.PeerInfo
		for _, p := range s.Peers {
			if strings.EqualFold(args[2], p.Name) || args[2] == p.Address {
				peers = append(peers, p)
			}
		}
		if len(peers) != 1 {
			return fmt.Errorf("未找到唯一的目标设备")
		}
		inv, err := diag.PeerInvite(peers[0].Address, peers[0].Fingerprint)
		if err != nil {
			return err
		}
		return query(args[0], inv, out)
	}
	if len(args) != 1 || (args[0] != "version" && args[0] != "proxy") {
		return fmt.Errorf("relay-check version 或 relay-check proxy，配对链接从标准输入读取")
	}
	raw, err := io.ReadAll(io.LimitReader(in, 4097))
	if err != nil || len(raw) > 4096 {
		return fmt.Errorf("无法读取配对链接")
	}
	inv, err := pairing.Parse(strings.TrimSpace(string(raw)))
	if err != nil || inv.Token == "" || !pairing.IsLocal(inv.Address.Addr()) {
		return fmt.Errorf("需要有效的局域网配对链接")
	}
	return query(args[0], inv, out)
}
func query(kind string, inv pairing.Invite, out io.Writer) error {
	tlsConfig := inv.TLSConfig()
	if inv.Token == "" {
		tlsConfig.GetClientCertificate = host.TrialClientCertificate
	}
	client := http.Client{Transport: &http.Transport{DialContext: inv.DialContext, TLSClientConfig: tlsConfig, DisableKeepAlives: true}, Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequest("GET", "https://"+inv.Authority()+"/trial/check/"+kind, nil)
	if err != nil {
		return fmt.Errorf("请求创建失败")
	}
	if inv.Token != "" {
		req.Header.Set("Authorization", "Bearer "+inv.Token)
	}
	res, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("连接或配对证书核验失败")
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return fmt.Errorf("诊断失败 HTTP %d，检查试用版本、配对和桌面状态", res.StatusCode)
	}
	var result struct {
		Version string            `json:"version"`
		Desktop string            `json:"desktop"`
		State   string            `json:"state"`
		Checks  map[string]string `json:"checks,omitempty"`
	}
	if json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&result) != nil || result.Version == "" || (kind == "proxy" && len(result.Checks) == 0) {
		return fmt.Errorf("诊断回执不完整")
	}
	return json.NewEncoder(out).Encode(result)
}
func main() {
	if err := run(os.Args[1:], os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
