package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const (
	discoveryCodePrefix = "LX1C."
)

type waitForSignal struct{}

var discoveryAPI = "https://linkx.mushayu.com/api/v1"

var errOfferPending = errors.New("等待对方上线，自动重试中")
var errDiscoveryPending = errors.New("配对回应尚未提交")

type discoveryResponse struct {
	Code string `json:"code"`
}

func discoveryInvite(id string) string { return discoveryCodePrefix + id }

func parseDiscoveryInvite(code string) (string, bool, error) {
	code = strings.Join(strings.Fields(code), "")
	if !strings.HasPrefix(code, discoveryCodePrefix) {
		return "", false, nil
	}
	id := strings.TrimPrefix(code, discoveryCodePrefix)
	decoded, err := base64.RawURLEncoding.DecodeString(id)
	if err != nil || len(id) != 32 || len(decoded) != 24 {
		return "", true, invalidCode
	}
	return id, true, nil
}

func discoveryRequest(ctx context.Context, method, path string, input any, output any) error {
	return signalRequest(ctx, method, path, input, output, nil)
}
func signalRequest(ctx context.Context, method, path string, input, output any, ticket *string) error {
	var body io.Reader
	if input != nil {
		encoded, err := json.Marshal(input)
		if err != nil {
			return errors.New("无法准备连接信息")
		}
		body = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctx, method, discoveryAPI+path, body)
	if err != nil {
		return errors.New("无法连接 LinkX 发现服务")
	}
	if input != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	if ticket != nil {
		req.Header.Set("LinkX-Relay", "1")
		req.Header.Set("LinkX-Lanes", "2")
	}
	if method == http.MethodGet && strings.HasPrefix(path, "/pairs/") && ctx.Value(waitForSignal{}) != nil {
		req.Header.Set("LinkX-Wait", "1")
	}
	client := &http.Client{Timeout: 6 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return errors.New("LinkX 发现服务暂时不可用，请检查网络后重试")
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotFound && method == http.MethodGet && strings.HasSuffix(path, "/answer") {
		return errDiscoveryPending
	}
	if res.StatusCode == http.StatusNotFound && method == http.MethodGet && strings.HasSuffix(path, "/offer") {
		return errOfferPending
	}
	if res.StatusCode == http.StatusNotFound {
		return errors.New("等待对方上线，自动重试中")
	}
	if res.StatusCode == http.StatusConflict {
		return errors.New("正在重新协商连接")
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return fmt.Errorf("LinkX 发现服务返回状态 %d", res.StatusCode)
	}
	if ticket != nil {
		*ticket = res.Header.Get("LinkX-Relay-Ticket")
		if extra := res.Header.Get("LinkX-Data-Tickets"); *ticket != "" && extra != "" && len(extra) <= 128 {
			*ticket += "," + extra
		}
	}
	if output != nil {
		if err := json.NewDecoder(io.LimitReader(res.Body, 40<<10)).Decode(output); err != nil {
			return errors.New("LinkX 发现服务返回的数据无效")
		}
	}
	return nil
}

func publishDiscoveryOffer(ctx context.Context, inv signal, code string) error {
	return discoveryRequest(ctx, http.MethodPost, "/pairs/"+inv.ID, map[string]string{"code": code}, nil)
}

func fetchDiscoveryOffer(ctx context.Context, id string) (string, error) {
	var response discoveryResponse
	if err := discoveryRequest(ctx, http.MethodGet, "/pairs/"+id+"/offer", nil, &response); err != nil {
		return "", err
	}
	if response.Code == "" {
		return "", errors.New("连接信息已过期")
	}
	return response.Code, nil
}

func publishDiscoveryAnswer(ctx context.Context, id, code string) error {
	return discoveryRequest(ctx, http.MethodPut, "/pairs/"+id+"/answer", map[string]string{"code": code}, nil)
}

func fetchDiscoveryAnswer(ctx context.Context, id string) (string, error) {
	var response discoveryResponse
	if err := discoveryRequest(ctx, http.MethodGet, "/pairs/"+id+"/answer", nil, &response); err != nil {
		return "", err
	}
	if response.Code == "" {
		return "", errDiscoveryPending
	}
	return response.Code, nil
}

func deleteDiscoveryPair(id string) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = discoveryRequest(ctx, http.MethodDelete, "/pairs/"+id, nil, nil)
}
