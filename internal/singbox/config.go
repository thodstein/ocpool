package singbox

import (
	"encoding/json"
	"fmt"
	"strings"
)

// BuildConfig генерирует полный валидный JSON-конфиг sing-box 1.14+.
//
// Структура проверена на реальных бинарниках sing-box 1.14.12 и
// sing-box-lx 1.14.12-lx.65 через `sing-box check`:
//   - верхнеуровневые log/inbounds/outbounds/endpoints/route;
//   - для каждого Node — mixed inbound "in-<tag>" и правило маршрутизации
//     в "out-<tag>";
//   - обычные протоколы — outbound "out-<tag>";
//   - wg/awg — endpoint "out-<tag>" в верхнеуровневом массиве endpoints
//     (в sing-box 1.14 WireGuard переехал из outbound в endpoint);
//   - в sing-box-lx AmneziaWG использует тот же тип endpoint "wireguard",
//     а поля jc/jmin/.../i1..i5 встроены в корень endpoint (а не вложены
//     в объект "amnezia": это подтверждено схемой option/wireguard_awg.go
//     и `sing-box check` на пиннинговой версии).
func BuildConfig(nodes []*Node, opts ConfigOptions) ([]byte, error) {
	flavor, err := normalizeFlavor(opts.Flavor)
	if err != nil {
		return nil, err
	}
	listen := strings.TrimSpace(opts.MixedListen)
	if listen == "" {
		listen = defaultListen
	}
	logLevel := strings.TrimSpace(opts.LogLevel)
	if logLevel == "" {
		logLevel = defaultLogLevel
	}

	// Локальные порты: используем заданные и детерминированно дополняем нулевые,
	// чтобы конфиг всегда содержал валидные уникальные listen_port.
	ports, err := assignListenPorts(nodes)
	if err != nil {
		return nil, err
	}

	root := map[string]any{
		"log": map[string]any{"level": logLevel},
	}

	inbounds := make([]any, 0, len(nodes))
	outbounds := make([]any, 0, len(nodes))
	endpoints := make([]any, 0)
	rules := make([]any, 0, len(nodes))
	usedTags := map[string]int{}

	for i, n := range nodes {
		if n == nil {
			return nil, fmt.Errorf("singbox: узел #%d равен nil", i)
		}
		proto := canonicalProtocol(n.Protocol)
		if proto == "" {
			return nil, fmt.Errorf("singbox: узел #%d (%q) имеет неизвестный протокол %q", i, n.Tag, n.Protocol)
		}
		if flavor == FlavorOfficial && nodeRequiresLX(n, proto) {
			return nil, fmt.Errorf(
				"singbox: узел %q использует %s, который доступен только в sing-box-lx; переключите flavor на %q",
				nodeLabel(n, i), lxFeatureName(n, proto), FlavorLX)
		}

		baseTag := strings.TrimSpace(n.Tag)
		if baseTag == "" {
			baseTag = fmt.Sprintf("%s-%d", proto, i+1)
		}
		tag := uniqueTag(baseTag, usedTags)
		inTag := "in-" + tag
		outTag := "out-" + tag

		inbounds = append(inbounds, map[string]any{
			"type":        "mixed",
			"tag":         inTag,
			"listen":      listen,
			"listen_port": ports[i],
		})
		// Правило единообразно ссылается на "out-<tag>": для обычных протоколов
		// это outbound, для wg/awg — endpoint с тем же тегом.
		rules = append(rules, map[string]any{
			"inbound":  []string{inTag},
			"outbound": outTag,
		})

		switch proto {
		case "wg", "awg":
			ep, err := buildWireGuardEndpoint(n, proto, outTag)
			if err != nil {
				return nil, fmt.Errorf("singbox: узел %q: %w", nodeLabel(n, i), err)
			}
			endpoints = append(endpoints, ep)
		default:
			ob, err := buildOutbound(n, proto, outTag, opts)
			if err != nil {
				return nil, fmt.Errorf("singbox: узел %q: %w", nodeLabel(n, i), err)
			}
			outbounds = append(outbounds, ob)
		}
	}

	root["inbounds"] = inbounds
	if len(outbounds) > 0 {
		root["outbounds"] = outbounds
	}
	if len(endpoints) > 0 {
		root["endpoints"] = endpoints
	}
	root["route"] = map[string]any{"rules": rules}

	data, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("singbox: кодирование конфига: %w", err)
	}
	return append(data, '\n'), nil
}

// normalizeFlavor приводит значение flavor к каноническому.
func normalizeFlavor(f string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(f)) {
	case "", FlavorOfficial, "off":
		return FlavorOfficial, nil
	case FlavorLX, "lx", "singbox-lx", "sing_box_lx", "singboxlx":
		return FlavorLX, nil
	default:
		return "", fmt.Errorf("singbox: неизвестный flavor %q (ожидается %q или %q)", f, FlavorOfficial, FlavorLX)
	}
}

// nodeRequiresLX сообщает, использует ли узел возможности форка sing-box-lx.
func nodeRequiresLX(n *Node, proto string) bool {
	if proto == "awg" || proto == "masque" {
		return true
	}
	if strings.EqualFold(strings.TrimSpace(n.Network), "xhttp") {
		return true
	}
	return false
}

func lxFeatureName(n *Node, proto string) string {
	switch {
	case proto == "awg":
		return "AmneziaWG (awg)"
	case proto == "masque":
		return "MASQUE"
	case strings.EqualFold(n.Network, "xhttp"):
		return "транспорт xhttp"
	default:
		return "расширение sing-box-lx"
	}
}

func nodeLabel(n *Node, i int) string {
	if strings.TrimSpace(n.Tag) != "" {
		return n.Tag
	}
	if n.Server != "" {
		return fmt.Sprintf("%s://%s:%d", n.Protocol, n.Server, n.Port)
	}
	return fmt.Sprintf("#%d", i)
}

// uniqueTag возвращает тег, уникальный в пределах конфига.
func uniqueTag(base string, used map[string]int) string {
	if _, ok := used[base]; !ok {
		used[base] = 1
		return base
	}
	for k := 2; ; k++ {
		cand := fmt.Sprintf("%s-%d", base, k)
		if _, ok := used[cand]; !ok {
			used[cand] = 1
			return cand
		}
	}
}

// assignListenPorts возвращает порт для каждого узла: заданный LocalPort либо
// первый свободный порт диапазона DefaultPortStart..DefaultPortEnd, не
// занятый другими узлами этого же конфига.
func assignListenPorts(nodes []*Node) ([]int, error) {
	ports := make([]int, len(nodes))
	used := map[int]bool{}

	// Сначала фиксируем явно заданные порты и проверяем дубликаты.
	for i, n := range nodes {
		if n != nil && n.LocalPort > 0 {
			if n.LocalPort < 1 || n.LocalPort > 65535 {
				return nil, fmt.Errorf("singbox: узел #%d: некорректный local_port %d", i, n.LocalPort)
			}
			if used[n.LocalPort] {
				return nil, fmt.Errorf("singbox: дублирующий local_port %d", n.LocalPort)
			}
			used[n.LocalPort] = true
			ports[i] = n.LocalPort
		}
	}

	// Затем дополняем нулевые.
	for i, n := range nodes {
		if n == nil || ports[i] != 0 {
			continue
		}
		p := 0
		for cand := DefaultPortStart; cand <= DefaultPortEnd; cand++ {
			if !used[cand] {
				p = cand
				break
			}
		}
		if p == 0 {
			// Диапазон исчерпан (более 99 узлов) — продолжаем выше диапазона.
			for cand := DefaultPortEnd + 1; cand <= 65535; cand++ {
				if !used[cand] {
					p = cand
					break
				}
			}
		}
		if p == 0 {
			return nil, fmt.Errorf("singbox: не удалось выделить listen-порт для узла #%d", i)
		}
		used[p] = true
		ports[i] = p
	}
	return ports, nil
}

// ---------------------------------------------------------------------------
// Outbounds
// ---------------------------------------------------------------------------

func buildOutbound(n *Node, proto, tag string, opts ConfigOptions) (map[string]any, error) {
	ob := map[string]any{
		"tag":         tag,
		"server":      n.Server,
		"server_port": n.Port,
	}

	switch proto {
	case "vless":
		ob["type"] = "vless"
		if n.UUID != "" {
			ob["uuid"] = n.UUID
		}
		if flow := strings.TrimSpace(n.Extra["flow"]); flow != "" {
			ob["flow"] = flow
		}
		if tls := buildTLS(n, opts, false); tls != nil {
			ob["tls"] = tls
		}
		tr, err := buildTransport(n)
		if err != nil {
			return nil, err
		}
		if tr != nil {
			ob["transport"] = tr
		}

	case "vmess":
		ob["type"] = "vmess"
		if n.UUID != "" {
			ob["uuid"] = n.UUID
		}
		security := n.Method
		if security == "" {
			security = "auto"
		}
		ob["security"] = security
		ob["alter_id"] = 0
		if aid := strings.TrimSpace(n.Extra["alter_id"]); aid != "" {
			ob["alter_id"] = atoiOr(aid, 0)
		}
		if tls := buildTLS(n, opts, false); tls != nil {
			ob["tls"] = tls
		}
		tr, err := buildTransport(n)
		if err != nil {
			return nil, err
		}
		if tr != nil {
			ob["transport"] = tr
		}

	case "trojan":
		ob["type"] = "trojan"
		if n.Password != "" {
			ob["password"] = n.Password
		}
		if flow := strings.TrimSpace(n.Extra["flow"]); flow != "" {
			ob["flow"] = flow
		}
		if tls := buildTLS(n, opts, true); tls != nil {
			ob["tls"] = tls
		}
		tr, err := buildTransport(n)
		if err != nil {
			return nil, err
		}
		if tr != nil {
			ob["transport"] = tr
		}

	case "ss":
		ob["type"] = "shadowsocks"
		if n.Method != "" {
			ob["method"] = n.Method
		}
		if n.Password != "" {
			ob["password"] = n.Password
		}

	case "hy2":
		ob["type"] = "hysteria2"
		if n.Password != "" {
			ob["password"] = n.Password
		}
		if tls := buildTLS(n, opts, true); tls != nil {
			ob["tls"] = tls
		}
		if obfs := strings.TrimSpace(n.Extra["obfs"]); obfs != "" {
			obfsObj := map[string]any{"type": obfs}
			if pw := strings.TrimSpace(n.Extra["obfs_password"]); pw != "" {
				obfsObj["password"] = pw
			}
			ob["obfs"] = obfsObj
		}
		if up := atoiOr(n.Extra["up_mbps"], 0); up > 0 {
			ob["up_mbps"] = up
		}
		if down := atoiOr(n.Extra["down_mbps"], 0); down > 0 {
			ob["down_mbps"] = down
		}

	case "tuic":
		ob["type"] = "tuic"
		if n.UUID != "" {
			ob["uuid"] = n.UUID
		}
		if n.Password != "" {
			ob["password"] = n.Password
		}
		if cc := strings.TrimSpace(n.Extra["congestion_control"]); cc != "" {
			ob["congestion_control"] = cc
		}
		if mode := strings.TrimSpace(n.Extra["udp_relay_mode"]); mode != "" {
			ob["udp_relay_mode"] = mode
		}
		if tls := buildTLS(n, opts, true); tls != nil {
			ob["tls"] = tls
		}

	case "masque":
		buildMasque(ob, n, opts)

	default:
		return nil, fmt.Errorf("неподдерживаемый outbound-протокол %q", proto)
	}

	return ob, nil
}

// buildTLS собирает блок tls. force=true для протоколов, где TLS обязателен
// (trojan/hy2/tuic/masque).
func buildTLS(n *Node, opts ConfigOptions, force bool) map[string]any {
	realityOn := n.Reality != nil && n.Reality.Enabled
	enabled := force || n.TLS || realityOn
	if !enabled {
		return nil
	}
	tls := map[string]any{"enabled": true}

	serverName := n.SNI
	if serverName == "" && n.Server != "" {
		// Явный server_name делает конфиг предсказуемее (особенно Trojan/Hy2/TUIC).
		serverName = n.Server
	}
	if serverName != "" {
		tls["server_name"] = serverName
	}
	if n.Insecure {
		tls["insecure"] = true
	}
	if len(n.ALPN) > 0 {
		tls["alpn"] = append([]string(nil), n.ALPN...)
	}

	fp := strings.TrimSpace(n.Fingerprint)
	if realityOn && fp == "" {
		// Reality-клиент обязан использовать uTLS; безопасный дефолт.
		fp = "chrome"
	}
	if fp != "" {
		tls["utls"] = map[string]any{"enabled": true, "fingerprint": fp}
	}

	if realityOn {
		rc := map[string]any{"enabled": true}
		if n.Reality.PublicKey != "" {
			rc["public_key"] = n.Reality.PublicKey
		}
		if n.Reality.ShortID != "" {
			rc["short_id"] = n.Reality.ShortID
		}
		// spider_x отсутствует в схеме outbound reality sing-box 1.14
		// (поле удалено), поэтому не эмитим его — иначе `sing-box check`
		// упадёт с "unknown field". Значение сохраняется в Node.Reality.SpiderX.
		tls["reality"] = rc
	}

	if opts.RecordFragment {
		// Поле присутствует в OutboundTLSOptions и lx, и официального ядра 1.14.12;
		// включается только по требованию (lx-специфичный сценарий ТЗ).
		tls["record_fragment"] = true
	}
	return tls
}

// buildTransport собирает блок transport. Для tcp/пустого транспорта блок
// не создаётся: в sing-box 1.14 явный {"type":"tcp"} является неизвестным.
func buildTransport(n *Node) (map[string]any, error) {
	network := strings.ToLower(strings.TrimSpace(n.Network))
	switch network {
	case "", "tcp", "raw":
		return nil, nil

	case "ws":
		t := map[string]any{"type": "ws"}
		if n.Path != "" {
			t["path"] = n.Path
		}
		headers := map[string]any{}
		if n.Host != "" {
			headers["Host"] = n.Host
		}
		if len(headers) > 0 {
			t["headers"] = headers
		}
		return t, nil

	case "grpc":
		t := map[string]any{"type": "grpc"}
		svc := n.GRPCService
		if svc == "" {
			svc = n.Extra["service_name"]
		}
		if svc != "" {
			t["service_name"] = svc
		}
		return t, nil

	case "httpupgrade":
		t := map[string]any{"type": "httpupgrade"}
		if n.Path != "" {
			t["path"] = n.Path
		}
		if n.Host != "" {
			t["host"] = n.Host
		}
		return t, nil

	case "xhttp":
		t := map[string]any{"type": "xhttp"}
		if n.Path != "" {
			t["path"] = n.Path
		}
		if n.Host != "" {
			t["host"] = n.Host
		}
		mode := strings.TrimSpace(n.Extra["xhttp_mode"])
		if mode == "" {
			mode = "auto"
		}
		t["mode"] = mode
		return t, nil

	case "http":
		t := map[string]any{"type": "http"}
		if n.Path != "" {
			t["path"] = n.Path
		}
		if n.Host != "" {
			t["host"] = n.Host
		}
		if n.Method != "" {
			t["method"] = n.Method
		}
		return t, nil

	default:
		// Неизвестный транспорт не эмитим, чтобы не получить невалидный конфиг.
		return nil, fmt.Errorf("неподдерживаемый транспорт %q для протокола %q", n.Network, n.Protocol)
	}
}

// buildMasque заполняет outbound типа masque (sing-box-lx, CONNECT-IP/RFC 9484).
func buildMasque(ob map[string]any, n *Node, opts ConfigOptions) {
	ob["type"] = "masque"
	if tls := buildTLS(n, opts, true); tls != nil {
		ob["tls"] = tls
	}
	if n.PrivateKey != "" {
		ob["private_key"] = n.PrivateKey
	}
	if n.PublicKey != "" {
		ob["public_key"] = n.PublicKey
	}

	var v4, v6 string
	for _, addr := range n.LocalAddress {
		addr = strings.TrimSpace(addr)
		if addr == "" {
			continue
		}
		if strings.Contains(addr, ":") {
			if v6 == "" {
				v6 = addr
			}
		} else if v4 == "" {
			v4 = addr
		}
	}
	if v4 == "" {
		v4 = strings.TrimSpace(n.Extra["ip"])
	}
	if v6 == "" {
		v6 = strings.TrimSpace(n.Extra["ipv6"])
	}
	if v4 != "" {
		ob["ip"] = v4
	}
	if v6 != "" {
		ob["ipv6"] = v6
	}
	if uri := strings.TrimSpace(n.Extra["uri"]); uri != "" {
		ob["uri"] = uri
	}
	profile := strings.TrimSpace(n.Extra["profile"])
	if profile == "" {
		// Профиль по умолчанию у ядра — cloudflare (требует ключи); если ключей
		// нет, но задан URI, это стандартный CONNECT-IP endpoint.
		if n.PrivateKey != "" && n.PublicKey != "" {
			profile = "cloudflare"
		} else if n.Extra["uri"] != "" {
			profile = "standard"
		}
	}
	if profile != "" {
		ob["profile"] = profile
	}
	if vhttp := strings.TrimSpace(n.Extra["vhttp"]); vhttp != "" {
		ob["vhttp"] = vhttp
	}
	if mtu := atoiOr(n.Extra["mtu"], 0); mtu > 0 {
		ob["mtu"] = mtu
	}
	if ka := strings.TrimSpace(n.Extra["keep_alive_period"]); ka != "" {
		ob["keep_alive_period"] = ka
	}
	if it := strings.TrimSpace(n.Extra["idle_timeout"]); it != "" {
		ob["idle_timeout"] = it
	}
}

// ---------------------------------------------------------------------------
// Endpoints (WireGuard / AmneziaWG)
// ---------------------------------------------------------------------------

// buildWireGuardEndpoint строит верхнеуровневый endpoint. Для awg добавляет
// AmneziaWG-параметры в корень (реальная схема sing-box-lx 1.14).
func buildWireGuardEndpoint(n *Node, proto, tag string) (map[string]any, error) {
	ep := map[string]any{
		"type": "wireguard",
		"tag":  tag,
	}
	if len(n.LocalAddress) > 0 {
		ep["address"] = append([]string(nil), n.LocalAddress...)
	}
	if n.PrivateKey != "" {
		ep["private_key"] = n.PrivateKey
	}
	if mtu := atoiOr(n.Extra["mtu"], 0); mtu > 0 {
		ep["mtu"] = mtu
	}

	peer := map[string]any{}
	if n.Server != "" {
		peer["address"] = n.Server
	}
	if n.Port > 0 {
		peer["port"] = n.Port
	}
	if n.PublicKey != "" {
		peer["public_key"] = n.PublicKey
	}
	if n.PreSharedKey != "" {
		peer["pre_shared_key"] = n.PreSharedKey
	}
	// Полный туннель: весь трафик через пира.
	peer["allowed_ips"] = []string{"0.0.0.0/0", "::/0"}
	if len(n.Reserved) > 0 {
		reserved := make([]any, 0, len(n.Reserved))
		for _, r := range n.Reserved {
			reserved = append(reserved, r)
		}
		peer["reserved"] = reserved
	}
	ep["peers"] = []any{peer}

	if proto == "awg" && n.AWG != nil {
		addAWGFields(ep, n.AWG)
	}
	return ep, nil
}

// addAWGFields встраивает AmneziaWG-параметры в корень endpoint согласно
// option/wireguard_awg.go (AmneziaWGOptions встроен без обёртки).
func addAWGFields(ep map[string]any, a *AWGParams) {
	if a.JC > 0 {
		ep["jc"] = a.JC
	}
	if a.JMin > 0 {
		ep["jmin"] = a.JMin
	}
	if a.JMax > 0 {
		ep["jmax"] = a.JMax
	}
	if a.S1 > 0 {
		ep["s1"] = a.S1
	}
	if a.S2 > 0 {
		ep["s2"] = a.S2
	}
	// H1..H4 в схеме — AWGRange: принимают и число, и строку "N-M".
	// Контракт пакета хранит их строками, поэтому эмитим строки как есть:
	// непустая строка-число корректно десериализуется.
	if a.H1 != "" {
		ep["h1"] = a.H1
	}
	if a.H2 != "" {
		ep["h2"] = a.H2
	}
	if a.H3 != "" {
		ep["h3"] = a.H3
	}
	if a.H4 != "" {
		ep["h4"] = a.H4
	}
	if a.I1 != "" {
		ep["i1"] = a.I1
	}
	if a.I2 != "" {
		ep["i2"] = a.I2
	}
	if a.I3 != "" {
		ep["i3"] = a.I3
	}
	if a.I4 != "" {
		ep["i4"] = a.I4
	}
	if a.I5 != "" {
		ep["i5"] = a.I5
	}
}
