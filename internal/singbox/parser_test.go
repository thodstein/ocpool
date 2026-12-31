package singbox

import (
	"encoding/base64"
	"strings"
	"testing"
)

func mustParse(t *testing.T, raw string) *Node {
	t.Helper()
	n, err := ParseURI(raw)
	if err != nil {
		t.Fatalf("ParseURI(%q) вернул ошибку: %v", raw, err)
	}
	if n == nil {
		t.Fatalf("ParseURI(%q) вернул nil", raw)
	}
	return n
}

func TestParseVLESSReality(t *testing.T) {
	raw := "vless://b831381d-6324-4d53-ad4f-8cda48b30811@reality.example.com:443" +
		"?encryption=none&security=reality&sni=www.microsoft.com&fp=chrome" +
		"&pbk=xN1Z3rJ8pQ2vK9mT4wY6bH0cF5aD7eG2iUoP3sR1tW8&sid=0123abcd" +
		"&flow=xtls-rprx-vision&type=tcp#Reality-Node"
	n := mustParse(t, raw)

	if n.Protocol != "vless" {
		t.Fatalf("protocol = %q, want vless", n.Protocol)
	}
	if n.UUID != "b831381d-6324-4d53-ad4f-8cda48b30811" {
		t.Errorf("uuid = %q", n.UUID)
	}
	if n.Server != "reality.example.com" || n.Port != 443 {
		t.Errorf("endpoint = %s:%d", n.Server, n.Port)
	}
	if n.Tag != "Reality-Node" {
		t.Errorf("tag = %q", n.Tag)
	}
	if !n.TLS {
		t.Error("TLS должен быть включён для reality")
	}
	if n.SNI != "www.microsoft.com" {
		t.Errorf("sni = %q", n.SNI)
	}
	if n.Fingerprint != "chrome" {
		t.Errorf("fp = %q", n.Fingerprint)
	}
	if n.Reality == nil || !n.Reality.Enabled {
		t.Fatal("Reality должен быть включён")
	}
	if n.Reality.PublicKey != "xN1Z3rJ8pQ2vK9mT4wY6bH0cF5aD7eG2iUoP3sR1tW8" {
		t.Errorf("reality pbk = %q", n.Reality.PublicKey)
	}
	if n.Reality.ShortID != "0123abcd" {
		t.Errorf("reality sid = %q", n.Reality.ShortID)
	}
	if n.Extra["flow"] != "xtls-rprx-vision" {
		t.Errorf("flow = %q", n.Extra["flow"])
	}
	if n.Network != "tcp" {
		t.Errorf("network = %q, want tcp", n.Network)
	}
}

func TestParseVLESSXHTTP(t *testing.T) {
	raw := "vless://u@xh.example.com:443?security=tls&sni=xh.example.com&type=xhttp" +
		"&path=%2Fxhttp&host=xh.example.com&mode=auto#XH"
	n := mustParse(t, raw)
	if n.Network != "xhttp" {
		t.Fatalf("network = %q, want xhttp", n.Network)
	}
	if n.Path != "/xhttp" || n.Host != "xh.example.com" {
		t.Errorf("xhttp path/host = %q/%q", n.Path, n.Host)
	}
	if n.Extra["xhttp_mode"] != "auto" {
		t.Errorf("mode = %q", n.Extra["xhttp_mode"])
	}
}

func TestParseVMessBase64JSON(t *testing.T) {
	jsonCfg := `{"v":"2","ps":"VMess WS","add":"vm.example.com","port":"8080",` +
		`"id":"b831381d-6324-4d53-ad4f-8cda48b30811","aid":"0","scy":"auto",` +
		`"net":"ws","type":"none","host":"vm.example.com","path":"/ray","tls":""}`
	b64 := base64.StdEncoding.EncodeToString([]byte(jsonCfg))
	n := mustParse(t, "vmess://"+b64)

	if n.Protocol != "vmess" {
		t.Fatalf("protocol = %q", n.Protocol)
	}
	if n.Server != "vm.example.com" || n.Port != 8080 {
		t.Errorf("endpoint = %s:%d", n.Server, n.Port)
	}
	if n.UUID != "b831381d-6324-4d53-ad4f-8cda48b30811" {
		t.Errorf("uuid = %q", n.UUID)
	}
	if n.Network != "ws" || n.Path != "/ray" || n.Host != "vm.example.com" {
		t.Errorf("transport = %s host=%q path=%q", n.Network, n.Host, n.Path)
	}
	if n.Tag != "VMess WS" {
		t.Errorf("tag = %q", n.Tag)
	}
	if n.Method != "auto" {
		t.Errorf("method = %q, want auto", n.Method)
	}
}

func TestParseVMessURLLike(t *testing.T) {
	raw := "vmess://b831381d-6324-4d53-ad4f-8cda48b30811@vm.example.com:443" +
		"?encryption=auto&security=tls&sni=vm.example.com&type=ws&path=%2Fws#VMURL"
	n := mustParse(t, raw)
	if n.Server != "vm.example.com" || n.Port != 443 {
		t.Fatalf("endpoint = %s:%d", n.Server, n.Port)
	}
	if n.Network != "ws" || n.Path != "/ws" {
		t.Errorf("ws path = %q net=%q", n.Path, n.Network)
	}
	if !n.TLS || n.SNI != "vm.example.com" {
		t.Errorf("tls=%v sni=%q", n.TLS, n.SNI)
	}
}

func TestParseTrojanGRPC(t *testing.T) {
	raw := "trojan://Troj4nPass@tr.example.com:443?security=tls&sni=tr.example.com" +
		"&alpn=h2%2Chttp%2F1.1&type=grpc&serviceName=trsvc#Trojan"
	n := mustParse(t, raw)

	if n.Protocol != "trojan" {
		t.Fatalf("protocol = %q", n.Protocol)
	}
	if n.Password != "Troj4nPass" {
		t.Errorf("password = %q", n.Password)
	}
	if !n.TLS {
		t.Error("trojan должен иметь TLS")
	}
	if n.SNI != "tr.example.com" {
		t.Errorf("sni = %q", n.SNI)
	}
	if len(n.ALPN) != 2 || n.ALPN[0] != "h2" || n.ALPN[1] != "http/1.1" {
		t.Errorf("alpn = %#v", n.ALPN)
	}
	if n.Network != "grpc" || n.GRPCService != "trsvc" {
		t.Errorf("grpc net=%q service=%q", n.Network, n.GRPCService)
	}
}

func TestParseShadowsocksSIP002(t *testing.T) {
	userInfo := base64.RawURLEncoding.EncodeToString([]byte("aes-256-gcm:ss-pass-123"))
	raw := "ss://" + userInfo + "@ss.example.com:8388#SS-SIP002"
	n := mustParse(t, raw)

	if n.Protocol != "ss" {
		t.Fatalf("protocol = %q", n.Protocol)
	}
	if n.Method != "aes-256-gcm" {
		t.Errorf("method = %q", n.Method)
	}
	if n.Password != "ss-pass-123" {
		t.Errorf("password = %q", n.Password)
	}
	if n.Server != "ss.example.com" || n.Port != 8388 {
		t.Errorf("endpoint = %s:%d", n.Server, n.Port)
	}
	if n.Tag != "SS-SIP002" {
		t.Errorf("tag = %q", n.Tag)
	}
}

func TestParseShadowsocksLegacyBase64(t *testing.T) {
	legacy := base64.StdEncoding.EncodeToString(
		[]byte("chacha20-ietf-poly1305:legacypw@ss-legacy.example.com:9999"))
	n := mustParse(t, "ss://"+legacy+"#Legacy")
	if n.Method != "chacha20-ietf-poly1305" || n.Password != "legacypw" {
		t.Errorf("method/pass = %q/%q", n.Method, n.Password)
	}
	if n.Server != "ss-legacy.example.com" || n.Port != 9999 {
		t.Errorf("endpoint = %s:%d", n.Server, n.Port)
	}
}

func TestParseHysteria2(t *testing.T) {
	for _, scheme := range []string{"hysteria2", "hy2"} {
		raw := scheme + "://hy2-auth-password@hy.example.com:443?sni=hy.example.com&insecure=1&alpn=h3#Hy2"
		n := mustParse(t, raw)
		if n.Protocol != "hy2" {
			t.Fatalf("%s protocol = %q, want hy2", scheme, n.Protocol)
		}
		if n.Password != "hy2-auth-password" {
			t.Errorf("password = %q", n.Password)
		}
		if !n.TLS || !n.Insecure {
			t.Errorf("tls=%v insecure=%v", n.TLS, n.Insecure)
		}
		if n.SNI != "hy.example.com" || len(n.ALPN) != 1 || n.ALPN[0] != "h3" {
			t.Errorf("sni=%q alpn=%#v", n.SNI, n.ALPN)
		}
	}
}

func TestParseTUIC(t *testing.T) {
	raw := "tuic://b831381d-6324-4d53-ad4f-8cda48b30811:tuic-secret@tuic.example.com:443" +
		"?sni=tuic.example.com&alpn=h3&congestion_control=bbr#TUIC"
	n := mustParse(t, raw)
	if n.Protocol != "tuic" {
		t.Fatalf("protocol = %q", n.Protocol)
	}
	if n.UUID != "b831381d-6324-4d53-ad4f-8cda48b30811" || n.Password != "tuic-secret" {
		t.Errorf("uuid/pass = %q/%q", n.UUID, n.Password)
	}
	if n.Server != "tuic.example.com" || n.Port != 443 {
		t.Errorf("endpoint = %s:%d", n.Server, n.Port)
	}
	if n.Extra["congestion_control"] != "bbr" {
		t.Errorf("cc = %q", n.Extra["congestion_control"])
	}
	if !n.TLS || n.SNI != "tuic.example.com" {
		t.Errorf("tls=%v sni=%q", n.TLS, n.SNI)
	}
}

func TestParseWireGuard(t *testing.T) {
	// PSK содержит сырой '+': парсер обязан сохранить его как часть base64,
	// а не превратить в пробел (как сделал бы url.QueryUnescape).
	raw := "wg://yjFavisZu1Zjr8MknUFIlkTRJ3m3QCODn4Pk5I575LY%3D@wg.example.com:51820" +
		"?public_key=cbbaydK4ZyMIQZrfaj572fVVFKQQ15Z6z3Tis5dqlfc%3D" +
		"&preshared_key=IFhXfyx2ZvdLmjRgw7FGMmAIUK972fBnzbgsS+bab9Q%3D" +
		"&reserved=1,2,3&address=10.66.66.2/32&mtu=1420#WG-Node"
	n := mustParse(t, raw)

	if n.Protocol != "wg" {
		t.Fatalf("protocol = %q", n.Protocol)
	}
	if n.PrivateKey != "yjFavisZu1Zjr8MknUFIlkTRJ3m3QCODn4Pk5I575LY=" {
		t.Errorf("private = %q", n.PrivateKey)
	}
	if n.PublicKey != "cbbaydK4ZyMIQZrfaj572fVVFKQQ15Z6z3Tis5dqlfc=" {
		t.Errorf("public = %q", n.PublicKey)
	}
	if n.PreSharedKey != "IFhXfyx2ZvdLmjRgw7FGMmAIUK972fBnzbgsS+bab9Q=" {
		t.Errorf("psk = %q", n.PreSharedKey)
	}
	if n.Server != "wg.example.com" || n.Port != 51820 {
		t.Errorf("endpoint = %s:%d", n.Server, n.Port)
	}
	if len(n.Reserved) != 3 || n.Reserved[0] != 1 || n.Reserved[2] != 3 {
		t.Errorf("reserved = %#v", n.Reserved)
	}
	if len(n.LocalAddress) != 1 || n.LocalAddress[0] != "10.66.66.2/32" {
		t.Errorf("address = %#v", n.LocalAddress)
	}
	if n.Extra["mtu"] != "1420" {
		t.Errorf("mtu = %q", n.Extra["mtu"])
	}
}

func TestParseAmneziaWGConfLikeQuery(t *testing.T) {
	raw := "awg://AWG-PRIV-KEY@awg.example.com:51821?public_key=AWG-PUB-KEY" +
		"&address=10.77.77.2/32&jc=4&jmin=40&jmax=70&s1=10&s2=20" +
		"&h1=100-200&h2=300&h3=400&h4=500" +
		"&i1=%3Cb%200x1234%3E&i2=i2val&i3=i3val&i4=i4val&i5=i5val#AWG-Node"
	n := mustParse(t, raw)

	if n.Protocol != "awg" {
		t.Fatalf("protocol = %q", n.Protocol)
	}
	if n.Server != "awg.example.com" || n.Port != 51821 {
		t.Errorf("endpoint = %s:%d", n.Server, n.Port)
	}
	if n.PrivateKey != "AWG-PRIV-KEY" || n.PublicKey != "AWG-PUB-KEY" {
		t.Errorf("keys = %q / %q", n.PrivateKey, n.PublicKey)
	}
	if len(n.LocalAddress) != 1 || n.LocalAddress[0] != "10.77.77.2/32" {
		t.Errorf("address = %#v", n.LocalAddress)
	}
	if n.AWG == nil {
		t.Fatal("AWG params должны быть заполнены")
	}
	a := n.AWG
	if a.JC != 4 || a.JMin != 40 || a.JMax != 70 || a.S1 != 10 || a.S2 != 20 {
		t.Errorf("awg ints = jc%d jmin%d jmax%d s1%d s2%d", a.JC, a.JMin, a.JMax, a.S1, a.S2)
	}
	if a.H1 != "100-200" || a.H2 != "300" || a.H3 != "400" || a.H4 != "500" {
		t.Errorf("awg headers = %q %q %q %q", a.H1, a.H2, a.H3, a.H4)
	}
	if a.I1 != "<b 0x1234>" || a.I2 != "i2val" || a.I3 != "i3val" || a.I4 != "i4val" || a.I5 != "i5val" {
		t.Errorf("awg i1..i5 = %q %q %q %q %q", a.I1, a.I2, a.I3, a.I4, a.I5)
	}
}

func TestParseAmneziaWGJSON(t *testing.T) {
	jsonCfg := `{
		"private_key":"JSON-PRIV",
		"address":["10.88.88.2/32"],
		"peers":[{"address":"json-awg.example.com","port":51822,"public_key":"JSON-PUB","pre_shared_key":"JSON-PSK","reserved":[7,8,9]}],
		"jc":6,"jmin":41,"jmax":71,"s1":11,"s2":21,
		"h1":"11-22","h2":"33","h3":"44","h4":"55",
		"i1":"<b 0x9999>","i2":"a","i3":"b","i4":"c","i5":"d"
	}`
	b64 := base64.StdEncoding.EncodeToString([]byte(jsonCfg))
	n := mustParse(t, "awg://"+b64)

	if n.PrivateKey != "JSON-PRIV" {
		t.Errorf("private = %q", n.PrivateKey)
	}
	if n.Server != "json-awg.example.com" || n.Port != 51822 {
		t.Errorf("endpoint = %s:%d", n.Server, n.Port)
	}
	if n.PublicKey != "JSON-PUB" || n.PreSharedKey != "JSON-PSK" {
		t.Errorf("peer keys = %q / %q", n.PublicKey, n.PreSharedKey)
	}
	if len(n.LocalAddress) != 1 || n.LocalAddress[0] != "10.88.88.2/32" {
		t.Errorf("address = %#v", n.LocalAddress)
	}
	if len(n.Reserved) != 3 || n.Reserved[0] != 7 {
		t.Errorf("reserved = %#v", n.Reserved)
	}
	if n.AWG == nil || n.AWG.JC != 6 || n.AWG.H1 != "11-22" || n.AWG.I5 != "d" {
		t.Errorf("awg = %#v", n.AWG)
	}
}

func TestParseMASQUE(t *testing.T) {
	raw := "masque://mq.example.com:443?profile=standard" +
		"&uri=https%3A%2F%2Fmq.example.com%2F.well-known%2Fmasque%2Fip%2F*%2F*%2F" +
		"&ip=172.16.0.2&sni=mq.example.com#MQ"
	n := mustParse(t, raw)
	if n.Protocol != "masque" {
		t.Fatalf("protocol = %q", n.Protocol)
	}
	if n.Server != "mq.example.com" || n.Port != 443 {
		t.Errorf("endpoint = %s:%d", n.Server, n.Port)
	}
	if n.Extra["profile"] != "standard" {
		t.Errorf("profile = %q", n.Extra["profile"])
	}
	if !strings.Contains(n.Extra["uri"], "/.well-known/masque/ip/") {
		t.Errorf("uri = %q", n.Extra["uri"])
	}
	if len(n.LocalAddress) != 1 || n.LocalAddress[0] != "172.16.0.2" {
		t.Errorf("ip = %#v", n.LocalAddress)
	}
	if !n.TLS || n.SNI != "mq.example.com" {
		t.Errorf("tls=%v sni=%q", n.TLS, n.SNI)
	}
}

func TestParseURIErrors(t *testing.T) {
	bad := []string{
		"",
		"not-a-uri",
		"ftp://example.com",
		"vless://@:notaport", // хост пуст
		"ss://!!!notbase64!!!@host:8388",
	}
	for _, raw := range bad {
		if raw == "" {
			if _, err := ParseURI(raw); err == nil {
				t.Errorf("пустой URI должен давать ошибку")
			}
			continue
		}
		_, err := ParseURI(raw)
		if err == nil {
			t.Errorf("ParseURI(%q) ожидалась ошибка", raw)
		}
	}
}

func TestParseSubscriptionPlainList(t *testing.T) {
	body := strings.Join([]string{
		"# это комментарий",
		"vless://u1@one.example.com:443?security=tls&sni=one.example.com#One",
		"просто строка без схемы",
		"ss://" + base64.RawURLEncoding.EncodeToString([]byte("aes-256-gcm:pw")) + "@two.example.com:8388#Two",
		"",
	}, "\n")

	nodes, err := ParseSubscription(body)
	if err != nil {
		t.Fatalf("ParseSubscription: %v", err)
	}
	if len(nodes) != 2 {
		t.Fatalf("ожидалось 2 ноды, получено %d", len(nodes))
	}
	if nodes[0].Server != "one.example.com" || nodes[1].Server != "two.example.com" {
		t.Errorf("серверы = %q, %q", nodes[0].Server, nodes[1].Server)
	}
}

func TestParseSubscriptionBase64Body(t *testing.T) {
	plain := strings.Join([]string{
		"vless://u1@one.example.com:443?security=tls#One",
		"trojan://pw@three.example.com:443?sni=three.example.com#Three",
	}, "\n")
	// Оборачиваем base64 в переносы строк, как реальные подписки.
	encoded := base64.StdEncoding.EncodeToString([]byte(plain))
	var wrapped strings.Builder
	for i := 0; i < len(encoded); i += 32 {
		end := i + 32
		if end > len(encoded) {
			end = len(encoded)
		}
		wrapped.WriteString(encoded[i:end])
		wrapped.WriteByte('\n')
	}

	nodes, err := ParseSubscription(wrapped.String())
	if err != nil {
		t.Fatalf("ParseSubscription base64: %v", err)
	}
	if len(nodes) != 2 {
		t.Fatalf("ожидалось 2 ноды из base64, получено %d", len(nodes))
	}
	if nodes[0].Protocol != "vless" || nodes[1].Protocol != "trojan" {
		t.Errorf("протоколы = %q, %q", nodes[0].Protocol, nodes[1].Protocol)
	}
}

func TestParseSubscriptionEmpty(t *testing.T) {
	if _, err := ParseSubscription("   \n  "); err == nil {
		t.Error("пустая подписка должна вернуть ошибку")
	}
	if _, err := ParseSubscription("https://example.com/no-uri-here"); err == nil {
		t.Error("подписка без известных схем должна вернуть ошибку")
	}
}
