package netstack

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	utls "github.com/refraction-networking/utls"
	"golang.org/x/net/proxy"
)

// buildTransport собирает транспорт по конфигурации.
func buildTransport(cfg TransportConfig, globalUTLS bool) (*http.Transport, error) {
	tp := newBaseTransport()
	useUTLS := cfg.UseUTLS || globalUTLS

	proxyURL := strings.TrimSpace(cfg.ProxyURL)
	if proxyURL == "" {
		// Direct.
		if useUTLS {
			tp.DialTLSContext = utlsDialTLS(directDial)
			tp.ForceAttemptHTTP2 = false
		}
		return tp, nil
	}

	u, err := url.Parse(proxyURL)
	if err != nil {
		return nil, fmt.Errorf("некорректный URL прокси: %w", err)
	}

	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		if useUTLS {
			// uTLS до целевого хоста поверх HTTP-CONNECT туннеля.
			tp.DialContext = httpConnectDial(u)
			tp.DialTLSContext = utlsDialTLS(func(ctx context.Context, network, addr string) (net.Conn, error) {
				return httpConnectDial(u)(ctx, network, addr)
			})
			tp.ForceAttemptHTTP2 = false
		} else {
			tp.Proxy = http.ProxyURL(u)
		}
	case "socks5", "socks5h":
		dialer, err := socksDialer(u)
		if err != nil {
			return nil, err
		}
		ctxDial := contextDialer(dialer)
		if useUTLS {
			tp.DialContext = ctxDial
			tp.DialTLSContext = utlsDialTLS(ctxDial)
			tp.ForceAttemptHTTP2 = false
		} else {
			tp.DialContext = ctxDial
		}
	default:
		return nil, fmt.Errorf("неподдерживаемый тип прокси: %s", u.Scheme)
	}
	return tp, nil
}

// directDial — обычный TCP dial.
func directDial(ctx context.Context, network, addr string) (net.Conn, error) {
	return baseDialer().DialContext(ctx, network, addr)
}

// socksDialer создаёт SOCKS5 dialer (с поддержкой auth). socks5h подразумевает
// удалённое разрешение имён — x/net/proxy отправляет имя хоста в SOCKS.
func socksDialer(u *url.URL) (proxy.Dialer, error) {
	var auth *proxy.Auth
	if u.User != nil {
		auth = &proxy.Auth{
			User:     u.User.Username(),
			Password: "",
		}
		if p, ok := u.User.Password(); ok {
			auth.Password = p
		}
	}
	d, err := proxy.SOCKS5("tcp", u.Host, auth, &net.Dialer{
		Timeout:   dialTimeout,
		KeepAlive: 30 * time.Second,
	})
	if err != nil {
		return nil, fmt.Errorf("socks5 dialer: %w", err)
	}
	return d, nil
}

// contextDialer адаптирует proxy.Dialer к DialContext, если dialer не поддерживает
// контекст нативно.
func contextDialer(d proxy.Dialer) func(ctx context.Context, network, addr string) (net.Conn, error) {
	if cd, ok := d.(proxy.ContextDialer); ok {
		return cd.DialContext
	}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		type result struct {
			c   net.Conn
			err error
		}
		ch := make(chan result, 1)
		go func() {
			c, err := d.Dial(network, addr)
			ch <- result{c, err}
		}()
		select {
		case <-ctx.Done():
			go func() {
				r := <-ch
				if r.c != nil {
					_ = r.c.Close()
				}
			}()
			return nil, ctx.Err()
		case r := <-ch:
			return r.c, r.err
		}
	}
}

// httpConnectDial возвращает функцию dial, которая устанавливает TCP-соединение
// с HTTP(S)-прокси и делает CONNECT до целевого addr.
func httpConnectDial(proxyURL *url.URL) func(ctx context.Context, network, addr string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		proxyAddr := proxyURL.Host
		if proxyURL.Port() == "" {
			if strings.EqualFold(proxyURL.Scheme, "https") {
				proxyAddr = net.JoinHostPort(proxyURL.Hostname(), "443")
			} else {
				proxyAddr = net.JoinHostPort(proxyURL.Hostname(), "8080")
			}
		}
		d := baseDialer()
		pc, err := d.DialContext(ctx, "tcp", proxyAddr)
		if err != nil {
			return nil, fmt.Errorf("подключение к прокси %s: %w", proxyAddr, err)
		}
		// Для https-прокси соединение с самим прокси должно быть TLS.
		if strings.EqualFold(proxyURL.Scheme, "https") {
			tlsConf := &tls.Config{ServerName: proxyURL.Hostname()}
			tlsConn := tls.Client(pc, tlsConf)
			if err := tlsConn.HandshakeContext(ctx); err != nil {
				_ = pc.Close()
				return nil, fmt.Errorf("TLS с прокси: %w", err)
			}
			pc = tlsConn
		}

		req := &http.Request{
			Method: http.MethodConnect,
			URL:    &url.URL{Opaque: addr},
			Host:   addr,
			Header: make(http.Header),
		}
		if proxyURL.User != nil {
			token := base64.StdEncoding.EncodeToString([]byte(proxyURL.User.String()))
			req.Header.Set("Proxy-Authorization", "Basic "+token)
		}
		if err := req.Write(pc); err != nil {
			_ = pc.Close()
			return nil, fmt.Errorf("CONNECT запись: %w", err)
		}
		br := bufio.NewReader(pc)
		resp, err := http.ReadResponse(br, req)
		if err != nil {
			_ = pc.Close()
			return nil, fmt.Errorf("CONNECT ответ: %w", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			_ = pc.Close()
			return nil, fmt.Errorf("прокси CONNECT вернул %s", resp.Status)
		}
		// bufio.Reader мог забуферить данные после ответа — возвращаем conn,
		// который читает из буфера.
		if br.Buffered() > 0 {
			return &bufferedConn{Conn: pc, r: br}, nil
		}
		return pc, nil
	}
}

type bufferedConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *bufferedConn) Read(p []byte) (int, error) { return c.r.Read(p) }

// utlsDialTLS оборачивает базовый dial в uTLS-рукопожатие Chrome.
func utlsDialTLS(baseDial func(ctx context.Context, network, addr string) (net.Conn, error)) func(ctx context.Context, network, addr string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		raw, err := baseDial(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		host, _, err := net.SplitHostPort(addr)
		if err != nil {
			host = addr
		}
		cfg := &utls.Config{
			ServerName:         host,
			InsecureSkipVerify: false,
			NextProtos:         []string{"h2", "http/1.1"},
			MinVersion:         utls.VersionTLS12,
		}
		u := utls.UClient(raw, cfg, utls.HelloChrome_Auto)
		if err := u.HandshakeContext(ctx); err != nil {
			_ = raw.Close()
			return nil, fmt.Errorf("uTLS handshake: %w", err)
		}
		return u, nil
	}
}

// Warm выполняет лёгкий запрос к origin для прогрева TLS/HTTP2-соединений.
// Ошибка прогрева не является фатальной (соединение установится на основном запросе).
func Warm(ctx context.Context, tp *http.Transport, origin string) error {
	if origin == "" {
		return errors.New("пустой origin для прогрева")
	}
	u, err := url.Parse(origin)
	if err != nil {
		return err
	}
	u.Path = "/"
	client := &http.Client{Transport: tp, Timeout: 20 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, u.String(), nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	return nil
}
