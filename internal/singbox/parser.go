package singbox

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
)

// knownSchemes — все поддерживаемые схемы (в порядке поиска в строке).
var knownSchemes = []string{
	"vless", "vmess", "trojan", "ss", "hy2", "hysteria2",
	"tuic", "wg", "awg", "masque",
}

// canonicalProtocol приводит схему URI к каноническому имени протокола.
// Возвращает "", если схема не поддерживается.
func canonicalProtocol(scheme string) string {
	switch strings.ToLower(strings.TrimSpace(scheme)) {
	case "vless":
		return "vless"
	case "vmess":
		return "vmess"
	case "trojan":
		return "trojan"
	case "ss", "shadowsocks":
		return "ss"
	case "hy2", "hysteria2":
		return "hy2"
	case "tuic":
		return "tuic"
	case "wg", "wireguard":
		return "wg"
	case "awg", "amneziawg", "amnezia":
		return "awg"
	case "masque":
		return "masque"
	default:
		return ""
	}
}

// ParseURI парсит одну VPN-ссылку. Битая/неизвестная ссылка даёт ошибку
// с понятным текстом; функция не паникует на пользовательских данных.
func ParseURI(raw string) (*Node, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, errors.New("singbox: пустой URI")
	}
	scheme, rest, ok := splitScheme(raw)
	if !ok {
		return nil, fmt.Errorf("singbox: некорректный URI (отсутствует схема): %.100q", raw)
	}
	proto := canonicalProtocol(scheme)
	if proto == "" {
		return nil, fmt.Errorf("singbox: неподдерживаемая схема %q", scheme)
	}

	var (
		n   *Node
		err error
	)
	switch proto {
	case "vless":
		n, err = parseVLESS(rest)
	case "vmess":
		n, err = parseVMess(rest)
	case "trojan":
		n, err = parseTrojan(rest)
	case "ss":
		n, err = parseShadowsocks(rest)
	case "hy2":
		n, err = parseHysteria2(rest)
	case "tuic":
		n, err = parseTUIC(rest)
	case "wg":
		n, err = parseWireGuardLike(rest, false)
	case "awg":
		n, err = parseWireGuardLike(rest, true)
	case "masque":
		n, err = parseMASQUE(rest)
	}
	if err != nil {
		return nil, fmt.Errorf("singbox: разбор %s://: %w", scheme, err)
	}
	if n == nil {
		return nil, fmt.Errorf("singbox: разбор %s:// вернул пустой результат", scheme)
	}
	n.Protocol = proto
	if n.Extra == nil {
		n.Extra = map[string]string{}
	}
	return n, nil
}

// ParseSubscription парсит тело подписки: сначала пробует base64-декод всего
// тела, затем построчно извлекает URI известных схем. Строки без известной
// схемы и битые ссылки пропускаются (подписка не должна ломаться из-за одной строки).
func ParseSubscription(body string) ([]*Node, error) {
	body = strings.TrimSpace(body)
	if body == "" {
		return nil, errors.New("singbox: пустое тело подписки")
	}

	text := body
	if decoded, ok := decodeSubscriptionBody(body); ok && containsKnownScheme(decoded) {
		text = decoded
	}

	var nodes []*Node
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(strings.Trim(line, "\r"))
		if line == "" {
			continue
		}
		uri := extractURI(line)
		if uri == "" {
			continue // строка без известной схемы — игнорируется
		}
		n, err := ParseURI(uri)
		if err != nil || n == nil {
			continue // битая ссылка в подписке — пропускаем
		}
		nodes = append(nodes, n)
	}
	if len(nodes) == 0 {
		return nil, errors.New("singbox: в подписке не найдено ни одной поддерживаемой VPN-ссылки")
	}
	return nodes, nil
}

// extractURI находит в строке начало URI известной схемы и возвращает ссылку
// до конца строки, очищенную от окружающих кавычек/скобок.
func extractURI(line string) string {
	lower := strings.ToLower(line)
	best := -1
	for _, s := range knownSchemes {
		marker := s + "://"
		if i := strings.Index(lower, marker); i >= 0 {
			if best == -1 || i < best {
				best = i
			}
		}
	}
	if best < 0 {
		return ""
	}
	uri := strings.TrimSpace(line[best:])
	uri = strings.Trim(uri, "\"'<>()[]{} \t")
	// Отрезаем возможные хвосты разметки после пробела (в чистых ссылках пробелов нет).
	if i := strings.IndexAny(uri, " \t"); i >= 0 {
		uri = uri[:i]
	}
	return uri
}

// decodeSubscriptionBody пытается декодировать тело подписки как base64
// (с переносами строк и без), поддерживая стандартный и URL-алфавит.
func decodeSubscriptionBody(body string) (string, bool) {
	compact := strings.NewReplacer("\r", "", "\n", "", " ", "", "\t", "").Replace(body)
	if compact == "" {
		return "", false
	}
	for _, enc := range []*base64.Encoding{
		base64.StdEncoding,
		base64.RawStdEncoding,
		base64.URLEncoding,
		base64.RawURLEncoding,
	} {
		if decoded, err := enc.DecodeString(compact); err == nil {
			return string(decoded), true
		}
	}
	return "", false
}

func containsKnownScheme(s string) bool {
	lower := strings.ToLower(s)
	for _, scheme := range knownSchemes {
		if strings.Contains(lower, scheme+"://") {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// Общие примитивы разбора
// ---------------------------------------------------------------------------

func splitScheme(raw string) (scheme, rest string, ok bool) {
	i := strings.Index(raw, "://")
	if i <= 0 {
		return "", "", false
	}
	return raw[:i], raw[i+3:], true
}

// uriParts — разобранная по частям ссылка вида [userinfo@]host:port[path][?query][#fragment].
type uriParts struct {
	userinfo string
	hostport string
	path     string
	query    url.Values
	fragment string
}

// parseURIParts разбирает остаток после схемы. В отличие от url.Parse,
// сохраняет символ '+' в query (он часто встречается в base64-ключах)
// и устойчив к специальным символам в userinfo.
func parseURIParts(rest string) uriParts {
	p := uriParts{query: url.Values{}}

	if i := strings.Index(rest, "#"); i >= 0 {
		p.fragment = safeUnescape(rest[i+1:])
		rest = rest[:i]
	}
	if i := strings.Index(rest, "?"); i >= 0 {
		p.query = parseQueryPreservingPlus(rest[i+1:])
		rest = rest[:i]
	}
	authority := rest
	if i := strings.Index(rest, "/"); i >= 0 {
		authority = rest[:i]
		p.path = rest[i:]
	}
	if at := strings.LastIndex(authority, "@"); at >= 0 {
		p.userinfo = authority[:at]
		p.hostport = authority[at+1:]
	} else {
		p.hostport = authority
	}
	return p
}

// parseQueryPreservingPlus декодирует query, не превращая '+' в пробел:
// в VPN-ссылках '+' — часть base64-ключей, а не заменитель пробела.
func parseQueryPreservingPlus(q string) url.Values {
	v := url.Values{}
	for _, pair := range strings.Split(q, "&") {
		if pair == "" {
			continue
		}
		key, val, hasVal := strings.Cut(pair, "=")
		key = safeUnescape(key)
		if hasVal {
			val = safeUnescape(val)
		}
		v.Add(key, val)
	}
	return v
}

func safeUnescape(s string) string {
	if d, err := url.PathUnescape(s); err == nil {
		return d
	}
	if d, err := url.QueryUnescape(s); err == nil {
		return d
	}
	return s
}

// qFirst возвращает первое непустое значение по одному из имён (без учёта регистра).
func qFirst(q url.Values, names ...string) string {
	for _, name := range names {
		if v := q.Get(name); v != "" {
			return v
		}
	}
	for _, name := range names {
		for k, vals := range q {
			if strings.EqualFold(k, name) {
				for _, v := range vals {
					if v != "" {
						return v
					}
				}
			}
		}
	}
	return ""
}

func splitHostPort(hp string) (string, int) {
	hp = strings.TrimSpace(hp)
	if hp == "" {
		return "", 0
	}
	if host, portStr, err := net.SplitHostPort(hp); err == nil {
		return host, atoiOr(portStr, 0)
	}
	// Хост без порта (или IPv6 без скобок — редкий случай).
	if strings.Count(hp, ":") == 1 && !strings.HasPrefix(hp, "[") {
		h, p, ok := strings.Cut(hp, ":")
		if ok {
			return h, atoiOr(p, 0)
		}
	}
	return strings.Trim(hp, "[]"), 0
}

func atoiOr(s string, def int) int {
	s = strings.TrimSpace(s)
	if s == "" {
		return def
	}
	v, err := strconv.Atoi(s)
	if err != nil {
		return def
	}
	return v
}

func parseBoolish(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "1", "true", "yes", "on", "enabled":
		return true
	default:
		return false
	}
}

func splitCSV(s string) []string {
	if s == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func parseReserved(s string) []int {
	var out []int
	for _, p := range splitCSV(s) {
		// Иногда reserved кодируют как 3 байта через '-'.
		for _, piece := range strings.FieldsFunc(p, func(r rune) bool { return r == '-' || r == ' ' }) {
			if v, err := strconv.Atoi(strings.TrimSpace(piece)); err == nil {
				out = append(out, v)
			}
		}
	}
	return out
}

func parseAddressList(s string) []string {
	var out []string
	for _, a := range splitCSV(s) {
		a = strings.TrimSpace(a)
		if a != "" {
			out = append(out, a)
		}
	}
	return out
}

func ensureExtra(n *Node) map[string]string {
	if n.Extra == nil {
		n.Extra = map[string]string{}
	}
	return n.Extra
}

// applyTLSQuery заполняет TLS/Reality-поля из query-параметров ссылки.
func applyTLSQuery(n *Node, q url.Values) {
	security := strings.ToLower(qFirst(q, "security", "tls"))
	if sni := qFirst(q, "sni", "servername", "server_name", "peer"); sni != "" {
		n.SNI = sni
	}
	if fp := qFirst(q, "fp", "fingerprint", "utls"); fp != "" {
		n.Fingerprint = fp
	}
	if alpn := qFirst(q, "alpn"); alpn != "" {
		n.ALPN = splitCSV(alpn)
	}
	if v := qFirst(q, "allowInsecure", "allow_insecure", "insecure", "skip-cert-verify"); v != "" {
		n.Insecure = parseBoolish(v)
	}

	pbk := qFirst(q, "pbk", "public_key", "reality-public-key", "reality_public_key")
	sid := qFirst(q, "sid", "short_id", "shortid", "short-id")
	spx := qFirst(q, "spx", "spiderx", "spider_x", "spider-x")

	if security == "reality" || pbk != "" {
		n.TLS = true
		n.Reality = &RealitySettings{Enabled: true, PublicKey: pbk, ShortID: sid, SpiderX: spx}
	} else if security == "tls" || security == "xtls" {
		n.TLS = true
	}

	// TLS-only параметры иногда присутствуют без явного security=tls.
	if !n.TLS && (n.Fingerprint != "" || len(n.ALPN) > 0) {
		n.TLS = true
	}
}

// applyTransportQuery заполняет транспортные поля из query.
func applyTransportQuery(n *Node, q url.Values) {
	network := strings.ToLower(qFirst(q, "type", "network", "net", "transport"))
	if network == "" {
		network = "tcp"
	}
	// Нормализация исторических имён.
	switch network {
	case "raw":
		network = "tcp"
	case "h2":
		network = "http"
	case "websocket":
		network = "ws"
	case "grpc":
		network = "grpc"
	}
	n.Network = network
	if h := qFirst(q, "host", "requestHost", "request_host", "serviceNameHost"); h != "" {
		n.Host = h
	}
	if p := qFirst(q, "path", "pathname"); p != "" {
		n.Path = p
	}
	if svc := qFirst(q, "serviceName", "service_name", "service-name", "grpcServiceName"); svc != "" {
		n.GRPCService = svc
	}
	if mode := qFirst(q, "mode", "xhttp_mode", "xhttp-mode"); mode != "" {
		ensureExtra(n)["xhttp_mode"] = mode
	}
	if flow := qFirst(q, "flow", "flow_type"); flow != "" {
		ensureExtra(n)["flow"] = flow
	}
}

// ---------------------------------------------------------------------------
// VLESS
// ---------------------------------------------------------------------------

func parseVLESS(rest string) (*Node, error) {
	p := parseURIParts(rest)
	host, port := splitHostPort(p.hostport)
	if host == "" {
		return nil, errors.New("отсутствует сервер")
	}
	n := &Node{
		Server: host,
		Port:   port,
		UUID:   safeUnescape(p.userinfo),
		Tag:    p.fragment,
	}
	applyTLSQuery(n, p.query)
	applyTransportQuery(n, p.query)
	if enc := qFirst(p.query, "encryption"); enc != "" && enc != "none" {
		n.Method = enc
	}
	return n, nil
}

// ---------------------------------------------------------------------------
// VMess (base64 JSON и URL-форма)
// ---------------------------------------------------------------------------

func parseVMess(rest string) (*Node, error) {
	// Токен base64 заканчивается до первого '?' или '#'.
	token := rest
	if i := strings.IndexAny(token, "?#"); i >= 0 {
		token = token[:i]
	}
	compact := strings.NewReplacer("\r", "", "\n", "", " ", "", "\t", "").Replace(token)
	if obj, ok := decodeBase64JSON(compact); ok {
		return vmessFromJSON(obj, rest)
	}
	return vmessFromURL(rest)
}

func decodeBase64JSON(compact string) (map[string]any, bool) {
	if compact == "" {
		return nil, false
	}
	for _, enc := range []*base64.Encoding{
		base64.StdEncoding,
		base64.RawStdEncoding,
		base64.URLEncoding,
		base64.RawURLEncoding,
	} {
		decoded, err := enc.DecodeString(compact)
		if err != nil {
			continue
		}
		text := strings.TrimSpace(string(decoded))
		if !strings.HasPrefix(text, "{") {
			continue
		}
		var obj map[string]any
		if err := json.Unmarshal([]byte(text), &obj); err != nil {
			continue
		}
		return obj, true
	}
	return nil, false
}

func jsonString(obj map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := obj[k]; ok && v != nil {
			switch t := v.(type) {
			case string:
				if t != "" {
					return t
				}
			case float64:
				return strconv.FormatFloat(t, 'f', -1, 64)
			case bool:
				if t {
					return "1"
				}
				return "0"
			default:
				return fmt.Sprint(t)
			}
		}
	}
	return ""
}

func jsonInt(obj map[string]any, keys ...string) int {
	for _, key := range keys {
		v, ok := obj[key]
		if !ok || v == nil {
			continue
		}
		switch t := v.(type) {
		case float64:
			return int(t)
		case int:
			return t
		case string:
			if n := atoiOr(t, 0); n != 0 {
				return n
			}
		case bool:
			if t {
				return 1
			}
		}
	}
	return 0
}

func vmessFromJSON(obj map[string]any, fullRest string) (*Node, error) {
	host := jsonString(obj, "add", "host", "server")
	if host == "" {
		return nil, errors.New("в JSON vmess отсутствует add")
	}
	n := &Node{
		Server:      host,
		Port:        jsonInt(obj, "port"),
		UUID:        jsonString(obj, "id", "uuid"),
		Method:      jsonString(obj, "scy", "security", "cipher"),
		Tag:         jsonString(obj, "ps", "name", "tag"),
		Network:     strings.ToLower(jsonString(obj, "net", "network")),
		Host:        jsonString(obj, "host", "requestHost"),
		Path:        jsonString(obj, "path"),
		GRPCService: jsonString(obj, "serviceName", "service_name"),
	}
	if n.Network == "" {
		n.Network = "tcp"
	}
	if n.Network == "h2" {
		n.Network = "http"
	}
	if n.Method == "" {
		n.Method = "auto"
	}
	// grpc serviceName в некоторых клиентах лежит в path.
	if n.GRPCService == "" && n.Network == "grpc" {
		n.GRPCService = jsonString(obj, "path")
	}

	tlsMode := strings.ToLower(jsonString(obj, "tls"))
	sni := jsonString(obj, "sni", "serverName")
	fp := jsonString(obj, "fp", "fingerprint")
	alpn := jsonString(obj, "alpn")
	pbk := jsonString(obj, "pbk", "publicKey")
	sid := jsonString(obj, "sid", "shortId")
	spx := jsonString(obj, "spx", "spiderX")
	if sni != "" {
		n.SNI = sni
	}
	if fp != "" {
		n.Fingerprint = fp
	}
	if alpn != "" {
		n.ALPN = splitCSV(alpn)
	}
	// allowInsecure/insecure — прямые флаги; verify_cert имеет обратный смысл.
	if ai, ok := obj["allowInsecure"]; ok {
		n.Insecure = jsonBool(ai)
	} else if ins := jsonString(obj, "insecure"); ins != "" {
		n.Insecure = parseBoolish(ins)
	} else if vc := jsonString(obj, "verify_cert"); vc != "" {
		n.Insecure = !parseBoolish(vc)
	}
	if pbk != "" || tlsMode == "reality" {
		n.TLS = true
		n.Reality = &RealitySettings{Enabled: true, PublicKey: pbk, ShortID: sid, SpiderX: spx}
	} else if tlsMode == "tls" {
		n.TLS = true
	}
	if !n.TLS && (fp != "" || len(n.ALPN) > 0) {
		n.TLS = true
	}
	if flow := jsonString(obj, "flow"); flow != "" {
		ensureExtra(n)["flow"] = flow
	}
	if mode := jsonString(obj, "mode", "type"); mode != "" && n.Network == "xhttp" {
		ensureExtra(n)["xhttp_mode"] = mode
	}
	if n.Tag == "" {
		// Фрагмент URL имеет приоритет над ps только если ps пуст; но ps уже взят.
		if p := parseURIParts(fullRest); p.fragment != "" {
			n.Tag = p.fragment
		}
	}
	return n, nil
}

func jsonBool(v any) bool {
	switch t := v.(type) {
	case bool:
		return t
	case float64:
		return t != 0
	case string:
		return parseBoolish(t)
	}
	return false
}

func vmessFromURL(rest string) (*Node, error) {
	p := parseURIParts(rest)
	host, port := splitHostPort(p.hostport)
	if host == "" {
		return nil, errors.New("отсутствует сервер")
	}
	n := &Node{
		Server: host,
		Port:   port,
		UUID:   safeUnescape(p.userinfo),
		Tag:    p.fragment,
		Method: qFirst(p.query, "encryption", "scy", "cipher"),
	}
	if n.Method == "" {
		n.Method = "auto"
	}
	applyTLSQuery(n, p.query)
	applyTransportQuery(n, p.query)
	return n, nil
}

// ---------------------------------------------------------------------------
// Trojan
// ---------------------------------------------------------------------------

func parseTrojan(rest string) (*Node, error) {
	p := parseURIParts(rest)
	host, port := splitHostPort(p.hostport)
	if host == "" {
		return nil, errors.New("отсутствует сервер")
	}
	n := &Node{
		Server:   host,
		Port:     port,
		Password: safeUnescape(p.userinfo),
		Tag:      p.fragment,
		TLS:      true, // Trojan всегда работает поверх TLS
	}
	applyTLSQuery(n, p.query)
	applyTransportQuery(n, p.query)
	return n, nil
}

// ---------------------------------------------------------------------------
// Shadowsocks (SIP002 и legacy base64)
// ---------------------------------------------------------------------------

func parseShadowsocks(rest string) (*Node, error) {
	// Отделяем fragment и query (plugin).
	var fragment, rawQuery string
	if i := strings.Index(rest, "#"); i >= 0 {
		fragment = safeUnescape(rest[i+1:])
		rest = rest[:i]
	}
	if i := strings.Index(rest, "?"); i >= 0 {
		rawQuery = rest[i+1:]
		rest = rest[:i]
	}
	q := parseQueryPreservingPlus(rawQuery)

	var method, password, hostport string
	var credOK bool

	if at := strings.LastIndex(rest, "@"); at >= 0 {
		// SIP002: ss://[base64(method:password) или method:password]@host:port
		userPart := rest[:at]
		hostport = rest[at+1:]
		decoded := decodeSSUserInfo(userPart)
		method, password, credOK = splitMethodPassword(decoded)
	} else {
		// Legacy: ss://base64(method:password@host:port)
		decoded, ok := decodeSSLegacy(rest)
		if !ok {
			return nil, errors.New("ни SIP002 userinfo@host, ни legacy-base64 не распознаны")
		}
		if at := strings.LastIndex(decoded, "@"); at >= 0 {
			userInfo := decoded[:at]
			hostport = decoded[at+1:]
			method, password, credOK = splitMethodPassword(userInfo)
		} else {
			method, password, credOK = splitMethodPassword(decoded)
		}
	}

	host, port := splitHostPort(hostport)
	if host == "" {
		return nil, errors.New("отсутствует сервер")
	}
	if !credOK || method == "" {
		return nil, errors.New("не удалось определить method:password (ожидается method:password или base64 от него)")
	}
	n := &Node{
		Server:   host,
		Port:     port,
		Method:   method,
		Password: password,
		Tag:      fragment,
	}
	if plugin := qFirst(q, "plugin"); plugin != "" {
		ensureExtra(n)["plugin"] = plugin
	}
	return n, nil
}

// decodeSSUserInfo декодирует userinfo SIP002: это либо base64(method:password),
// либо уже открытый текст method:password (возможно percent-encoded).
func decodeSSUserInfo(userPart string) string {
	unescaped := safeUnescape(userPart)
	if strings.Contains(unescaped, ":") {
		return unescaped
	}
	compact := strings.TrimSpace(userPart)
	for _, enc := range []*base64.Encoding{
		base64.RawURLEncoding, base64.URLEncoding,
		base64.RawStdEncoding, base64.StdEncoding,
	} {
		if b, err := enc.DecodeString(compact); err == nil {
			s := string(b)
			if strings.Contains(s, ":") {
				return s
			}
		}
	}
	return unescaped
}

func decodeSSLegacy(s string) (string, bool) {
	compact := strings.NewReplacer("\r", "", "\n", "", " ", "", "\t", "").Replace(s)
	for _, enc := range []*base64.Encoding{
		base64.RawURLEncoding, base64.URLEncoding,
		base64.RawStdEncoding, base64.StdEncoding,
	} {
		if b, err := enc.DecodeString(compact); err == nil {
			return string(b), true
		}
	}
	return "", false
}

// splitMethodPassword делит credentials по первому двоеточию (пароль может
// содержать ':'). ok=false, если разделитель отсутствует.
func splitMethodPassword(s string) (method, password string, ok bool) {
	if i := strings.Index(s, ":"); i >= 0 {
		return s[:i], s[i+1:], true
	}
	return s, "", false
}

// ---------------------------------------------------------------------------
// Hysteria2
// ---------------------------------------------------------------------------

func parseHysteria2(rest string) (*Node, error) {
	p := parseURIParts(rest)
	host, port := splitHostPort(p.hostport)
	if host == "" {
		return nil, errors.New("отсутствует сервер")
	}
	n := &Node{
		Server: host,
		Port:   port,
		Tag:    p.fragment,
		TLS:    true, // hysteria2 всегда поверх TLS/QUIC
	}
	ui := safeUnescape(p.userinfo)
	if u, pw, ok := strings.Cut(ui, ":"); ok {
		n.Username = u
		n.Password = pw
	} else {
		n.Password = ui
	}
	applyTLSQuery(n, p.query)
	if obfs := qFirst(p.query, "obfs"); obfs != "" {
		ensureExtra(n)["obfs"] = obfs
	}
	if obfsPW := qFirst(p.query, "obfs-password", "obfs_password", "obfspassword"); obfsPW != "" {
		ensureExtra(n)["obfs_password"] = obfsPW
	}
	if up := qFirst(p.query, "up", "upmbps"); up != "" {
		ensureExtra(n)["up_mbps"] = up
	}
	if down := qFirst(p.query, "down", "downmbps"); down != "" {
		ensureExtra(n)["down_mbps"] = down
	}
	return n, nil
}

// ---------------------------------------------------------------------------
// TUIC
// ---------------------------------------------------------------------------

func parseTUIC(rest string) (*Node, error) {
	p := parseURIParts(rest)
	host, port := splitHostPort(p.hostport)
	if host == "" {
		return nil, errors.New("отсутствует сервер")
	}
	n := &Node{
		Server: host,
		Port:   port,
		Tag:    p.fragment,
		TLS:    true, // TUIC работает поверх TLS/QUIC
	}
	ui := safeUnescape(p.userinfo)
	if u, pw, ok := strings.Cut(ui, ":"); ok {
		n.UUID = u
		n.Password = pw
	} else {
		n.UUID = ui
	}
	if pw := qFirst(p.query, "password", "passwd"); pw != "" {
		n.Password = pw
	}
	if uuid := qFirst(p.query, "uuid"); uuid != "" {
		n.UUID = uuid
	}
	applyTLSQuery(n, p.query)
	if cc := qFirst(p.query, "congestion_control", "congestion-control", "cc"); cc != "" {
		ensureExtra(n)["congestion_control"] = cc
	}
	if mode := qFirst(p.query, "udp_relay_mode", "udp-relay-mode", "udp_mode"); mode != "" {
		ensureExtra(n)["udp_relay_mode"] = mode
	}
	return n, nil
}

// ---------------------------------------------------------------------------
// WireGuard / AmneziaWG
// ---------------------------------------------------------------------------

func parseWireGuardLike(rest string, awg bool) (*Node, error) {
	p := parseURIParts(rest)
	n := &Node{}

	// Самодостаточный blob в теле (JSON / base64-JSON / INI-конфиг) обрабатываем
	// первым: он может содержать и endpoint, и ключи, и AWG-параметры. Важно не
	// принять base64-алфавит (в нём есть '/') за host:port.
	mainToken := rest
	if i := strings.IndexAny(mainToken, "?#"); i >= 0 {
		mainToken = mainToken[:i]
	}
	if looksLikeConfigBlob(mainToken) {
		mergeEncodedBlob(n, mainToken, awg)
	}

	// Authority [userinfo@]host:port применяем только если он реально похож на
	// endpoint (есть порт либо host — домен/IP); иначе это был blob.
	if host, port := splitHostPort(p.hostport); port > 0 || looksLikeHost(host) {
		if host != "" {
			n.Server = host
		}
		if port > 0 {
			n.Port = port
		}
	}
	if ui := safeUnescape(p.userinfo); ui != "" {
		n.PrivateKey = ui
	}
	if p.fragment != "" {
		n.Tag = p.fragment
	}

	q := p.query
	if v := qFirst(q, "private_key", "privatekey", "priv", "key"); v != "" {
		n.PrivateKey = v
	}
	if v := qFirst(q, "public_key", "publickey", "peer_public_key", "peerkey", "pub"); v != "" {
		n.PublicKey = v
	}
	if v := qFirst(q, "preshared_key", "pre_shared_key", "presharedkey", "psk"); v != "" {
		n.PreSharedKey = v
	}
	if v := qFirst(q, "reserved", "reserve"); v != "" {
		n.Reserved = parseReserved(v)
	}
	if v := qFirst(q, "address", "addresses", "local_address", "localaddress", "ip", "ips"); v != "" {
		n.LocalAddress = parseAddressList(v)
	}
	if v := qFirst(q, "mtu"); v != "" {
		ensureExtra(n)["mtu"] = v
	}
	// Формат "всё в query": endpoint/server/port.
	if v := qFirst(q, "endpoint", "server", "host"); v != "" {
		h, pp := splitHostPort(v)
		if h != "" {
			n.Server = h
		}
		if pp > 0 {
			n.Port = pp
		}
	}
	if v := qFirst(q, "port"); v != "" {
		if pp := atoiOr(v, 0); pp > 0 {
			n.Port = pp
		}
	}
	if v := qFirst(q, "peer"); v != "" && n.PublicKey == "" {
		// Некоторые форматы несут peer как host:port:ключ — не типовой случай.
		ensureExtra(n)["peer"] = v
	}

	if awg {
		// Параметры из query имеют приоритет, но не должны затирать AWG,
		// уже разобранный из JSON/INI-блоба, если query пуст.
		if qa := parseAWGQuery(q); qa != nil {
			n.AWG = qa
		}
	}

	// Вставка .conf-подобного текста через параметр config/conf/cfg.
	if conf := qFirst(q, "config", "conf", "cfg", "profile_config", "wg_config"); conf != "" {
		mergeConfText(n, conf, awg)
	}
	return n, nil
}

// looksLikeHost сообщает, что строка похожа на домен или IP-адрес, а не на
// фрагмент base64/ключа.
func looksLikeHost(h string) bool {
	h = strings.Trim(strings.TrimSpace(h), "[]")
	if h == "" {
		return false
	}
	if net.ParseIP(h) != nil {
		return true
	}
	if strings.Contains(h, ".") {
		return true
	}
	return strings.EqualFold(h, "localhost")
}

func looksLikeConfigBlob(s string) bool {
	t := strings.TrimSpace(s)
	if t == "" {
		return false
	}
	if strings.HasPrefix(t, "{") {
		return true
	}
	if strings.Contains(t, "[Interface]") || strings.Contains(t, "[Peer]") ||
		strings.Contains(t, "PrivateKey") || strings.Contains(t, "private_key") {
		return true
	}
	// base64-блок, который после декода содержит conf/JSON.
	if decoded, ok := decodeSSLegacy(t); ok {
		if strings.Contains(decoded, "[Interface]") || strings.Contains(decoded, "PrivateKey") ||
			strings.Contains(decoded, "{") || strings.Contains(decoded, "jc") {
			return true
		}
	}
	return false
}

func mergeEncodedBlob(n *Node, blob string, awg bool) {
	t := strings.TrimSpace(blob)
	if strings.HasPrefix(t, "{") {
		var obj map[string]any
		if err := json.Unmarshal([]byte(t), &obj); err == nil {
			mergeJSONConfig(n, obj, awg)
			return
		}
	}
	if decoded, ok := decodeSSLegacy(t); ok {
		decoded = strings.TrimSpace(decoded)
		if strings.HasPrefix(decoded, "{") {
			var obj map[string]any
			if err := json.Unmarshal([]byte(decoded), &obj); err == nil {
				mergeJSONConfig(n, obj, awg)
				return
			}
		}
		mergeConfText(n, decoded, awg)
		return
	}
	mergeConfText(n, t, awg)
}

// parseAWGQuery извлекает jc/jmin/.../i5 из query (имена регистронезависимы).
func parseAWGQuery(q url.Values) *AWGParams {
	a := &AWGParams{
		JC:   atoiOr(qFirst(q, "jc", "Jc", "JC"), 0),
		JMin: atoiOr(qFirst(q, "jmin", "JMin", "Jmin"), 0),
		JMax: atoiOr(qFirst(q, "jmax", "JMax", "Jmax"), 0),
		S1:   atoiOr(qFirst(q, "s1", "S1"), 0),
		S2:   atoiOr(qFirst(q, "s2", "S2"), 0),
		H1:   qFirst(q, "h1", "H1"),
		H2:   qFirst(q, "h2", "H2"),
		H3:   qFirst(q, "h3", "H3"),
		H4:   qFirst(q, "h4", "H4"),
		I1:   qFirst(q, "i1", "I1"),
		I2:   qFirst(q, "i2", "I2"),
		I3:   qFirst(q, "i3", "I3"),
		I4:   qFirst(q, "i4", "I4"),
		I5:   qFirst(q, "i5", "I5"),
	}
	if awgEmpty(a) {
		return nil
	}
	return a
}

func awgEmpty(a *AWGParams) bool {
	return a.JC == 0 && a.JMin == 0 && a.JMax == 0 && a.S1 == 0 && a.S2 == 0 &&
		a.H1 == "" && a.H2 == "" && a.H3 == "" && a.H4 == "" &&
		a.I1 == "" && a.I2 == "" && a.I3 == "" && a.I4 == "" && a.I5 == ""
}

// mergeJSONConfig заполняет Node из JSON-представления AWG/WG-конфига.
// Поддерживаются как корневые поля, так и вложенные объекты "amnezia"/"awg".
func mergeJSONConfig(n *Node, obj map[string]any, awg bool) {
	get := func(keys ...string) string { return jsonString(obj, keys...) }

	if n.PrivateKey == "" {
		n.PrivateKey = get("private_key", "privateKey", "PrivateKey")
	}
	if n.PublicKey == "" {
		n.PublicKey = get("public_key", "publicKey", "PublicKey")
	}
	if n.PreSharedKey == "" {
		n.PreSharedKey = get("pre_shared_key", "preSharedKey", "PresharedKey", "preshared_key")
	}
	if len(n.LocalAddress) == 0 {
		// address может быть строкой ("10.0.0.2/32, fd::2/128") или массивом
		// (схема sing-box endpoint использует список).
		switch av := obj["address"].(type) {
		case []any:
			for _, v := range av {
				if s, ok := v.(string); ok && s != "" {
					n.LocalAddress = append(n.LocalAddress, s)
				}
			}
		case string:
			if av != "" {
				n.LocalAddress = parseAddressList(av)
			}
		}
		if len(n.LocalAddress) == 0 {
			if a := get("Address", "local_address", "localAddress"); a != "" {
				n.LocalAddress = parseAddressList(a)
			}
		}
	}
	if n.Server == "" {
		n.Server = get("server", "endpoint_host")
	}
	if n.Port == 0 {
		n.Port = jsonInt(obj, "port", "server_port")
	}
	if ep := get("endpoint", "Endpoint"); ep != "" {
		h, p := splitHostPort(ep)
		if h != "" {
			n.Server = h
		}
		if p > 0 {
			n.Port = p
		}
	}
	if len(n.Reserved) == 0 {
		if r := get("reserved"); r != "" {
			n.Reserved = parseReserved(r)
		}
	}
	if mtu := get("mtu"); mtu != "" {
		ensureExtra(n)["mtu"] = mtu
	}

	// Формат sing-box endpoint: peers: [{address, port, public_key,
	// pre_shared_key, reserved}].
	if peers, ok := obj["peers"].([]any); ok && len(peers) > 0 {
		if peer, ok := peers[0].(map[string]any); ok {
			if n.Server == "" {
				n.Server = jsonString(peer, "address", "server", "endpoint")
			}
			if n.Port == 0 {
				n.Port = jsonInt(peer, "port", "server_port")
			}
			if n.PublicKey == "" {
				n.PublicKey = jsonString(peer, "public_key", "publicKey")
			}
			if n.PreSharedKey == "" {
				n.PreSharedKey = jsonString(peer, "pre_shared_key", "preSharedKey")
			}
			if len(n.Reserved) == 0 {
				switch rv := peer["reserved"].(type) {
				case []any:
					for _, v := range rv {
						if f, ok := v.(float64); ok {
							n.Reserved = append(n.Reserved, int(f))
						}
					}
				case string:
					n.Reserved = parseReserved(rv)
				}
			}
		}
	}

	if awg {
		a := n.AWG
		if a == nil {
			a = &AWGParams{}
		}
		fillAWGFromMap(a, obj)
		// Вложенный вариант (amnezia/awg) — принимаем для совместимости с разными схемами.
		for _, key := range []string{"amnezia", "awg", "AmneziaWG", "amnezia_params"} {
			if nested, ok := obj[key].(map[string]any); ok {
				fillAWGFromMap(a, nested)
			}
		}
		if !awgEmpty(a) {
			n.AWG = a
		}
	}
}

func fillAWGFromMap(a *AWGParams, m map[string]any) {
	if v := jsonInt(m, "jc"); v != 0 && a.JC == 0 {
		a.JC = v
	}
	if v := jsonInt(m, "jmin"); v != 0 && a.JMin == 0 {
		a.JMin = v
	}
	if v := jsonInt(m, "jmax"); v != 0 && a.JMax == 0 {
		a.JMax = v
	}
	if v := jsonInt(m, "s1"); v != 0 && a.S1 == 0 {
		a.S1 = v
	}
	if v := jsonInt(m, "s2"); v != 0 && a.S2 == 0 {
		a.S2 = v
	}
	setStr := func(dst *string, keys ...string) {
		if *dst == "" {
			if s := jsonString(m, keys...); s != "" {
				*dst = s
			}
		}
	}
	setStr(&a.H1, "h1", "H1")
	setStr(&a.H2, "h2", "H2")
	setStr(&a.H3, "h3", "H3")
	setStr(&a.H4, "h4", "H4")
	setStr(&a.I1, "i1", "I1")
	setStr(&a.I2, "i2", "I2")
	setStr(&a.I3, "i3", "I3")
	setStr(&a.I4, "i4", "I4")
	setStr(&a.I5, "i5", "I5")
}

// mergeConfText парсит INI-подобный [Interface]/[Peer] конфиг AmneziaWG/WG
// и заполняет пустые поля Node.
func mergeConfText(n *Node, text string, awg bool) {
	sections := parseINI(text)
	if iface, ok := sections["interface"]; ok {
		if n.PrivateKey == "" {
			n.PrivateKey = iniGet(iface, "privatekey")
		}
		if len(n.LocalAddress) == 0 {
			if a := iniGet(iface, "address"); a != "" {
				n.LocalAddress = parseAddressList(a)
			}
		}
		if mtu := iniGet(iface, "mtu"); mtu != "" {
			ensureExtra(n)["mtu"] = mtu
		}
		if awg {
			a := n.AWG
			if a == nil {
				a = &AWGParams{}
			}
			fillAWGFromINI(a, iface)
			if !awgEmpty(a) {
				n.AWG = a
			}
		}
	}
	if peer, ok := sections["peer"]; ok {
		if n.PublicKey == "" {
			n.PublicKey = iniGet(peer, "publickey")
		}
		if n.PreSharedKey == "" {
			n.PreSharedKey = iniGet(peer, "presharedkey")
		}
		if ep := iniGet(peer, "endpoint"); ep != "" {
			h, p := splitHostPort(ep)
			if h != "" {
				n.Server = h
			}
			if p > 0 {
				n.Port = p
			}
		}
		if len(n.Reserved) == 0 {
			if r := iniGet(peer, "reserved"); r != "" {
				n.Reserved = parseReserved(r)
			}
		}
	}
	// Плоские ключи вне секций (вставка параметров без [Interface]/[Peer]).
	if flat, ok := sections[""]; ok && awg {
		a := n.AWG
		if a == nil {
			a = &AWGParams{}
		}
		fillAWGFromINI(a, flat)
		if !awgEmpty(a) {
			n.AWG = a
		}
	}
}

func fillAWGFromINI(a *AWGParams, kv map[string]string) {
	get := func(k string) string { return iniGet(kv, k) }
	if a.JC == 0 {
		a.JC = atoiOr(get("jc"), 0)
	}
	if a.JMin == 0 {
		a.JMin = atoiOr(get("jmin"), 0)
	}
	if a.JMax == 0 {
		a.JMax = atoiOr(get("jmax"), 0)
	}
	if a.S1 == 0 {
		a.S1 = atoiOr(get("s1"), 0)
	}
	if a.S2 == 0 {
		a.S2 = atoiOr(get("s2"), 0)
	}
	if a.H1 == "" {
		a.H1 = get("h1")
	}
	if a.H2 == "" {
		a.H2 = get("h2")
	}
	if a.H3 == "" {
		a.H3 = get("h3")
	}
	if a.H4 == "" {
		a.H4 = get("h4")
	}
	if a.I1 == "" {
		a.I1 = get("i1")
	}
	if a.I2 == "" {
		a.I2 = get("i2")
	}
	if a.I3 == "" {
		a.I3 = get("i3")
	}
	if a.I4 == "" {
		a.I4 = get("i4")
	}
	if a.I5 == "" {
		a.I5 = get("i5")
	}
}

// parseINI разбирает простой INI: [Section], key = value, комментарии #/;.
// Имена секций и ключей приводятся к нижнему регистру и очищаются от пробелов/дефисов.
func parseINI(text string) map[string]map[string]string {
	out := map[string]map[string]string{}
	section := ""
	out[section] = map[string]string{}
	for _, rawLine := range strings.Split(text, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.Contains(line, "]") {
			end := strings.Index(line, "]")
			section = normalizeINIKey(line[1:end])
			if _, ok := out[section]; !ok {
				out[section] = map[string]string{}
			}
			continue
		}
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			// Некоторые конфиги используют пробел/двоеточие.
			if k, v, f := strings.Cut(line, ":"); f {
				key, val, ok = k, v, true
			}
		}
		if !ok {
			continue
		}
		k := normalizeINIKey(key)
		v := strings.Trim(strings.TrimSpace(val), "\"'")
		if k != "" {
			out[section][k] = v
		}
	}
	return out
}

func normalizeINIKey(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.ReplaceAll(s, "-", "")
	s = strings.ReplaceAll(s, "_", "")
	s = strings.ReplaceAll(s, " ", "")
	return s
}

func iniGet(kv map[string]string, key string) string {
	if kv == nil {
		return ""
	}
	if v, ok := kv[normalizeINIKey(key)]; ok {
		return v
	}
	return ""
}

// ---------------------------------------------------------------------------
// MASQUE
// ---------------------------------------------------------------------------

func parseMASQUE(rest string) (*Node, error) {
	p := parseURIParts(rest)
	host, port := splitHostPort(p.hostport)
	if host == "" {
		return nil, errors.New("отсутствует сервер")
	}
	n := &Node{
		Server: host,
		Port:   port,
		Tag:    p.fragment,
		TLS:    true, // MASQUE (CONNECT-IP) работает поверх TLS/QUIC
	}
	if ui := safeUnescape(p.userinfo); ui != "" {
		if u, pw, ok := strings.Cut(ui, ":"); ok {
			n.Username = u
			n.Password = pw
		} else {
			n.Password = ui
		}
	}
	if v := qFirst(p.query, "sni", "server_name"); v != "" {
		n.SNI = v
	}
	if v := qFirst(p.query, "insecure", "allow_insecure", "skip_cert_verify"); v != "" {
		n.Insecure = parseBoolish(v)
	}
	if v := qFirst(p.query, "private_key", "privatekey", "pk"); v != "" {
		n.PrivateKey = v
	}
	if v := qFirst(p.query, "public_key", "publickey", "pub"); v != "" {
		n.PublicKey = v
	}
	if v := qFirst(p.query, "ip", "ipv4", "address"); v != "" {
		n.LocalAddress = append(n.LocalAddress, v)
	}
	if v := qFirst(p.query, "ipv6"); v != "" {
		n.LocalAddress = append(n.LocalAddress, v)
	}
	for _, key := range []string{"uri", "profile", "vhttp", "mtu", "keep_alive_period", "idle_timeout"} {
		if v := qFirst(p.query, key); v != "" {
			ensureExtra(n)[key] = v
		}
	}
	return n, nil
}
