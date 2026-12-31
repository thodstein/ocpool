package storage

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"ocpool/internal/crypto"
)

// ProxyInput — данные прокси-узла.
type ProxyInput struct {
	Name           string  `json:"name"`
	URI            string  `json:"uri"`
	Protocol       string  `json:"protocol,omitempty"`
	LocalPort      *int    `json:"local_port,omitempty"`
	SubscriptionID *string `json:"subscription_id,omitempty"`
}

const proxyColumns = `id, name, protocol, uri_enc, local_port, external_ip,
	country_code, latency_ms, status, subscription_id, last_checked_at, created_at`

func (s *Store) scanProxy(sc interface {
	Scan(dest ...any) error
}) (*ProxyNode, error) {
	var p ProxyNode
	var uriEnc []byte
	var localPort sql.NullInt64
	var externalIP, country, subID sql.NullString
	var latency sql.NullInt64
	var lastChecked sql.NullTime
	var created time.Time
	err := sc.Scan(
		&p.ID, &p.Name, &p.Protocol, &uriEnc, &localPort, &externalIP,
		&country, &latency, &p.Status, &subID, &lastChecked, &created,
	)
	if err != nil {
		return nil, err
	}
	p.LocalPort = ptrInt(localPort)
	p.ExternalIP = ptrString(externalIP)
	p.CountryCode = ptrString(country)
	p.LatencyMs = ptrInt(latency)
	p.SubscriptionID = ptrString(subID)
	p.LastCheckedAt = ptrTime(lastChecked)
	p.CreatedAt = created.UTC()
	// Сохраняем исходный blob: UpdateProxy перезаписывает uri_enc и без него
	// падает NOT NULL constraint failed.
	p.URIEnc = uriEnc
	if s.cipher != nil && len(uriEnc) > 0 {
		if plain, derr := s.cipher.Decrypt(uriEnc); derr == nil {
			p.URI = string(plain)
			p.URIMasked = crypto.MaskSecret(string(plain))
		}
	}
	return &p, nil
}

// DetectProtocol определяет протокол по схеме URI.
func DetectProtocol(uri string) string {
	u := strings.TrimSpace(uri)
	switch {
	case strings.HasPrefix(u, "vless://"):
		return "vless"
	case strings.HasPrefix(u, "vmess://"):
		return "vmess"
	case strings.HasPrefix(u, "trojan://"):
		return "trojan"
	case strings.HasPrefix(u, "ss://"):
		return "ss"
	case strings.HasPrefix(u, "hy2://"), strings.HasPrefix(u, "hysteria2://"):
		return "hy2"
	case strings.HasPrefix(u, "tuic://"):
		return "tuic"
	case strings.HasPrefix(u, "wg://"):
		return "wg"
	case strings.HasPrefix(u, "awg://"):
		return "awg"
	case strings.HasPrefix(u, "masque://"):
		return "masque"
	case strings.HasPrefix(u, "socks5h://"):
		return "socks5h"
	case strings.HasPrefix(u, "socks5://"):
		return "socks5"
	case strings.HasPrefix(u, "https://"):
		return "https"
	case strings.HasPrefix(u, "http://"):
		return "http"
	default:
		return "direct"
	}
}

// CreateProxy шифрует URI и создаёт прокси-узел.
func (s *Store) CreateProxy(ctx context.Context, in ProxyInput) (*ProxyNode, error) {
	uri := strings.TrimSpace(in.URI)
	if uri == "" {
		return nil, errors.New("uri прокси обязателен")
	}
	proto := in.Protocol
	if proto == "" {
		proto = DetectProtocol(uri)
	}
	enc, err := s.cipher.EncryptString(uri)
	if err != nil {
		return nil, err
	}
	id := crypto.RandomID("prx_")
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = strings.ToUpper(proto) + " " + id[4:10]
	}
	status := "UNKNOWN"
	_, err = s.writer.ExecContext(ctx, `
INSERT INTO proxies (id, name, protocol, uri_enc, local_port, status, subscription_id)
VALUES (?,?,?,?,?,?,?)`,
		id, name, proto, enc, nullInt64(in.LocalPort), status, nullString(in.SubscriptionID))
	if err != nil {
		return nil, err
	}
	return s.GetProxy(ctx, id)
}

// findOrCreateProxyByURI используется массовым импортом аккаунтов.
func (s *Store) findOrCreateProxyByURI(ctx context.Context, uri string) (string, error) {
	uri = strings.TrimSpace(uri)
	hash := crypto.HashSecret(uri)
	// Сравниваем через расшифровку: список прокси невелик.
	proxies, err := s.ListProxies(ctx)
	if err != nil {
		return "", err
	}
	for _, p := range proxies {
		if crypto.HashSecret(p.URI) == hash {
			return p.ID, nil
		}
	}
	p, err := s.CreateProxy(ctx, ProxyInput{URI: uri})
	if err != nil {
		return "", err
	}
	return p.ID, nil
}

// GetProxy возвращает прокси по ID.
func (s *Store) GetProxy(ctx context.Context, id string) (*ProxyNode, error) {
	row := s.reader.QueryRowContext(ctx,
		`SELECT `+proxyColumns+` FROM proxies WHERE id=?`, id)
	p, err := s.scanProxy(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return p, err
}

// ListProxies возвращает все прокси.
func (s *Store) ListProxies(ctx context.Context) ([]*ProxyNode, error) {
	rows, err := s.reader.QueryContext(ctx,
		`SELECT `+proxyColumns+` FROM proxies ORDER BY created_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*ProxyNode
	for rows.Next() {
		p, err := s.scanProxy(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// UpdateProxyInput — изменяемые поля прокси.
type UpdateProxyInput struct {
	Name      *string `json:"name,omitempty"`
	URI       *string `json:"uri,omitempty"`
	LocalPort *int    `json:"local_port,omitempty"`
	Status    *string `json:"status,omitempty"`
}

// UpdateProxy обновляет прокси.
func (s *Store) UpdateProxy(ctx context.Context, id string, in UpdateProxyInput) (*ProxyNode, error) {
	cur, err := s.GetProxy(ctx, id)
	if err != nil {
		return nil, err
	}
	name := cur.Name
	if in.Name != nil {
		name = *in.Name
	}
	port := cur.LocalPort
	if in.LocalPort != nil {
		port = in.LocalPort
	}
	status := cur.Status
	if in.Status != nil && *in.Status != "" {
		status = *in.Status
	}
	uriEnc := cur.URIEnc
	proto := cur.Protocol
	if in.URI != nil && strings.TrimSpace(*in.URI) != "" {
		uri := strings.TrimSpace(*in.URI)
		enc, err := s.cipher.EncryptString(uri)
		if err != nil {
			return nil, err
		}
		uriEnc = enc
		proto = DetectProtocol(uri)
	}
	_, err = s.writer.ExecContext(ctx, `
UPDATE proxies SET name=?, uri_enc=?, protocol=?, local_port=?, status=? WHERE id=?`,
		name, uriEnc, proto, nullInt64(port), status, id)
	if err != nil {
		return nil, err
	}
	return s.GetProxy(ctx, id)
}

// DeleteProxy удаляет прокси (у аккаунтов proxy_id станет NULL).
func (s *Store) DeleteProxy(ctx context.Context, id string) error {
	res, err := s.writer.ExecContext(ctx, `DELETE FROM proxies WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// UpdateProxyCheck сохраняет результат проверки прокси.
func (s *Store) UpdateProxyCheck(ctx context.Context, id, ip, country string, latencyMS int, status string) error {
	var ipV, cc any
	if ip != "" {
		ipV = ip
	}
	if country != "" {
		cc = country
	}
	var lat any
	if latencyMS > 0 {
		lat = latencyMS
	}
	_, err := s.writer.ExecContext(ctx, `
UPDATE proxies SET external_ip=?, country_code=?, latency_ms=?, status=?, last_checked_at=?
WHERE id=?`, ipV, cc, lat, status, time.Now().UTC(), id)
	return err
}

// BulkCreateProxies импортирует список URI; дубликаты пропускаются.
func (s *Store) BulkCreateProxies(ctx context.Context, uris []string, subscriptionID *string) (created, skipped int, errs []string) {
	existing, err := s.ListProxies(ctx)
	if err != nil {
		return 0, 0, []string{err.Error()}
	}
	known := make(map[string]struct{}, len(existing))
	for _, p := range existing {
		known[crypto.HashSecret(p.URI)] = struct{}{}
	}
	for i, u := range uris {
		u = strings.TrimSpace(u)
		if u == "" || strings.HasPrefix(u, "#") {
			continue
		}
		h := crypto.HashSecret(u)
		if _, ok := known[h]; ok {
			skipped++
			continue
		}
		in := ProxyInput{URI: u, SubscriptionID: subscriptionID}
		if _, err := s.CreateProxy(ctx, in); err != nil {
			errs = append(errs, "строка "+itoa(i+1)+": "+err.Error())
			continue
		}
		known[h] = struct{}{}
		created++
	}
	return
}
