package core

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode"

	"jig/modeladapter"
)

// LocalCredential is available only to local setup, never via the HTTP API.
func LocalCredential(baseURL, mode, secret string) (string, error) {
	return modeladapter.LocalCredential(baseURL, mode, secret)
}

func LookupCredential(baseURL, ref string) (string, bool) {
	return modeladapter.LookupCredential(baseURL, ref)
}

// ListModels performs an explicit, read-only discovery request. Never follow
// redirects with a credential or relay provider diagnostics into the terminal.
func ListModels(ctx context.Context, baseURL, ref string) ([]string, error) {
	if !modeladapter.ValidEndpoint(baseURL) {
		return nil, errors.New("模型地址无效")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(baseURL, "/")+"/models", nil)
	if err != nil {
		return nil, errors.New("模型地址无效")
	}
	var key string
	if ref != "" {
		key, _ = LookupCredential(baseURL, ref)
		if key == "" {
			return nil, errors.New("未找到凭据，请检查凭据来源")
		}
		req.Header.Set("Authorization", "Bearer "+key)
	}
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return nil, errors.New("连接失败，请检查地址和网络")
	}
	defer resp.Body.Close()
	if resp.StatusCode == 401 || resp.StatusCode == 403 {
		return nil, errors.New("认证失败，请检查凭据")
	}
	unavailable := errors.New("模型列表不可用，请手动填写模型名")
	if resp.StatusCode != 200 {
		return nil, unavailable
	}
	var data struct{ Data []struct{ ID string } }
	if json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&data) != nil {
		return nil, unavailable
	}
	var names []string
	for _, item := range data.Data {
		name := strings.TrimSpace(item.ID)
		if name != "" && len(name) <= 256 && strings.IndexFunc(name, unicode.IsControl) < 0 && (key == "" || !strings.Contains(name, key)) {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return nil, unavailable
	}
	return names, nil
}

func ForgetTemporaryCredential(baseURL, ref string) {
	modeladapter.ForgetTemporaryCredential(baseURL, ref)
}
