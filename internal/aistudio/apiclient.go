package aistudio

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	aiStudioOrigin = "https://aistudio.google.com"
	// practice: публичный веб-ключ AI Studio, вшитый в страницу aistudio.google.com
	// (нужен для вызовов MakerSuiteService вместе с SAPISIDHASH-подписью).
	aiStudioWebKey = "AIzaSyDdP816MREB3SkjZO04QXbjsigfcI0GWOs"
	makerRPCBase   = "https://alkalimakersuite-pa.clients6.google.com/$rpc/google.internal.alkali.applications.makersuite.v1.MakerSuiteService/"
	browserUA      = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/159.0.0.0 Safari/537.36"
)

// ErrSessionInvalid — cookies Google больше не действуют (401/403 от API).
var ErrSessionInvalid = errors.New("сессия AI Studio недействительна: обновите cookies")

// WebClient — прямой HTTPS-клиент к MakerSuiteService (ListModels) на основе
// cookie веб-сессии AI Studio и SAPISIDHASH-подписи.
type WebClient struct {
	Cookie string
	HTTP   *http.Client
}

func (c *WebClient) httpClient() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: 30 * time.Second}
}

// sapisidAuth строит заголовок Authorization (SAPISIDHASH + PHASH-варианты)
// по cookies веб-сессии Google. Формат:
//
//	SAPISIDHASH <ts>_<sha1(ts + " " + SAPISID + " " + origin)>
func sapisidAuth(cookie string, now time.Time) string {
	ts := strconv.FormatInt(now.Unix(), 10)
	hash := func(name string) string {
		v := cookieValue(cookie, name)
		if v == "" {
			return ""
		}
		h := sha1.Sum([]byte(ts + " " + v + " " + aiStudioOrigin))
		return hex.EncodeToString(h[:])
	}
	parts := []string{}
	if h := hash("SAPISID"); h != "" {
		parts = append(parts, "SAPISIDHASH "+ts+"_"+h)
	}
	if h := hash("__Secure-1PAPISID"); h != "" {
		parts = append(parts, "SAPISID1PHASH "+ts+"_"+h)
	}
	if h := hash("__Secure-3PAPISID"); h != "" {
		parts = append(parts, "SAPISID3PHASH "+ts+"_"+h)
	}
	return strings.Join(parts, " ")
}

// makerHeaders собирает заголовки запроса к MakerSuiteService.
func makerHeaders(cookie, method string) http.Header {
	h := make(http.Header)
	h.Set("Content-Type", "application/json+protobuf")
	h.Set("X-User-Agent", "grpc-web-javascript/0.1")
	h.Set("X-Goog-Api-Key", aiStudioWebKey)
	h.Set("X-Goog-AuthUser", "0")
	h.Set("Authorization", sapisidAuth(cookie, time.Now()))
	h.Set("Origin", aiStudioOrigin)
	h.Set("Referer", aiStudioOrigin+"/")
	h.Set("Cookie", cookie)
	h.Set("User-Agent", browserUA)
	h.Set("Accept", "*/*")
	h.Set("Accept-Language", "ru-RU,ru;q=0.9,en-US;q=0.8,en;q=0.7")
	h.Set("Sec-Fetch-Site", "same-site")
	h.Set("Sec-Fetch-Mode", "cors")
	h.Set("Sec-Fetch-Dest", "empty")
	_ = method
	return h
}

// ListModels запрашивает список моделей AI Studio через веб-сессию.
func (c *WebClient) ListModels(ctx context.Context) ([]ModelInfo, error) {
	if strings.TrimSpace(c.Cookie) == "" {
		return nil, ErrSessionInvalid
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, makerRPCBase+"ListModels", bytes.NewReader([]byte("[]")))
	if err != nil {
		return nil, err
	}
	req.Header = makerHeaders(c.Cookie, "ListModels")
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return nil, fmt.Errorf("запрос ListModels: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		if _, msg := ExtractRPCError(body); msg != "" {
			return nil, fmt.Errorf("%w (%s)", ErrSessionInvalid, msg)
		}
		return nil, ErrSessionInvalid
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("ListModels: HTTP %d", resp.StatusCode)
	}
	return ParseListModels(body)
}
