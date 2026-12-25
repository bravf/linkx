package main

import (
	"crypto/rand"
	"encoding/base64"

	"errors"
)

const discoveryAPIBase = "https://linkx.mushayu.com/api/v1"

var discoveryAPI = discoveryAPIBase
var errOfferPending = errors.New("等待对方上线")

func randomID() (string, error) {
	var b [24]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b[:]), nil
}

var invalidCode = errors.New("连接信息校验失败，请检查两端版本和系统时间")
