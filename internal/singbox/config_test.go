package singbox

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// Тестовые валидные WireGuard-ключи (32 байта base64).
const (
	testWGPriv = "yjFavisZu1Zjr8MknUFIlkTRJ3m3QCODn4Pk5I575LY="
	testWGPub  = "cbbaydK4ZyMIQZrfaj572fVVFKQQ15Z6z3Tis5dqlfc="
	testWGPSK  = "IFhXfyx2ZvdLmjRgw7FGMmAIUK972fBnzbgsS+bab9Q="
)

// allProtocolNodes возвращает по одному полностью заполненному узлу каждого
// протокола с уникальными локальными портами.
func allProtocolNodes() []*Node {
	return []*Node{
		{
			Tag: "vless-reality", Protocol: "vless", Server: "vr.example.com", Port: 443,
			LocalPort: 20801, UUID: "b831381d-6324-4d53-ad4f-8cda48b30811",
			TLS: true, SNI: "www.microsoft.com", Fingerprint: "chrome",
			Reality: &RealitySettings{Enabled: true, PublicKey: "xN1Z3rJ8pQ2vK9mT4wY6bH0cF5aD7eG2iUoP3sR1tW8", ShortID: "0123abcd"},
			Network: "xhttp", Host: "vr.example.com", Path: "/xhttp",
			Extra: map[string]string{"flow": "xtls-rprx-vision"},
		},
		{
			Tag: "vmess-ws", Protocol: "vmess", Server: "vm.example.com", Port: 80,
			LocalPort: 20802, UUID: "b831381d-6324-4d53-ad4f-8cda48b30811", Method: "auto",
			Network: "ws", Host: "vm.example.com", Path: "/ws",
		},
		{
			Tag: "trojan-grpc", Protocol: "trojan", Server: "tr.example.com", Port: 443,
			LocalPort: 20803, Password: "Troj4nPass", TLS: true, SNI: "tr.example.com",
			Network: "grpc", GRPCService: "trsvc",
		},
		{
			Tag: "ss", Protocol: "ss", Server: "ss.example.com", Port: 8388,
			LocalPort: 20804, Method: "aes-256-gcm", Password: "ss-pass",
		},
		{
			Tag: "hy2", Protocol: "hy2", Server: "hy.example.com", Port: 443,
			LocalPort: 20805, Password: "hy2-pass", TLS: true, SNI: "hy.example.com",
		},
		{
			Tag: "tuic", Protocol: "tuic", Server: "tuic.example.com", Port: 443,
			LocalPort: 20806, UUID: "b831381d-6324-4d53-ad4f-8cda48b30811", Password: "tuic-pass",
			TLS: true, SNI: "tuic.example.com", Extra: map[string]string{"congestion_control": "bbr"},
		},
		{
			Tag: "wg", Protocol: "wg", Server: "wg.example.com", Port: 51820,
			LocalPort: 20807, PrivateKey: testWGPriv, PublicKey: testWGPub, PreSharedKey: testWGPSK,
			LocalAddress: []string{"10.66.66.2/32"}, Reserved: []int{1, 2, 3},
		},
		{
			Tag: "awg", Protocol: "awg", Server: "awg.example.com", Port: 51821,
			LocalPort: 20808, PrivateKey: testWGPriv, PublicKey: testWGPub,
			LocalAddress: []string{"10.77.77.2/32"},
			AWG: &AWGParams{
				JC: 4, JMin: 40, JMax: 70, S1: 10, S2: 20,
				H1: "100-200", H2: "300", H3: "400", H4: "500",
				I1: "<b 0x1234>", I2: "i2", I3: "i3", I4: "i4", I5: "i5",
			},
		},
		{
			Tag: "masque", Protocol: "masque", Server: "mq.example.com", Port: 443,
			LocalPort: 20809, TLS: true, SNI: "mq.example.com",
			LocalAddress: []string{"172.16.0.2"},
			Extra: map[string]string{
				"profile": "standard",
				"uri":     "https://mq.example.com/.well-known/masque/ip/*/*/",
			},
		},
		{
			Tag: "vless-hu", Protocol: "vless", Server: "hu.example.com", Port: 443,
			LocalPort: 20810, UUID: "b831381d-6324-4d53-ad4f-8cda48b30811", TLS: true,
			Network: "httpupgrade", Host: "hu.example.com", Path: "/up",
		},
	}
}

func buildMap(t *testing.T, nodes []*Node, opts ConfigOptions) map[string]any {
	t.Helper()
	data, err := BuildConfig(nodes, opts)
	if err != nil {
		t.Fatalf("BuildConfig вернул ошибку: %v", err)
	}
	var root map[string]any
	if err := json.Unmarshal(data, &root); err != nil {
		t.Fatalf("BuildConfig выдал невалидный JSON: %v\n%s", err, string(data))
	}
	return root
}

func asSlice(t *testing.T, v any, name string) []any {
	t.Helper()
	s, ok := v.([]any)
	if !ok {
		t.Fatalf("%s имеет тип %T, ожидался массив", name, v)
	}
	return s
}

func findByTag(items []any, tag string) map[string]any {
	for _, it := range items {
		m, ok := it.(map[string]any)
		if !ok {
			continue
		}
		if m["tag"] == tag {
			return m
		}
	}
	return nil
}

func TestBuildConfigAllProtocolsShape(t *testing.T) {
	nodes := allProtocolNodes()
	root := buildMap(t, nodes, ConfigOptions{Flavor: FlavorLX})

	if _, ok := root["log"]; !ok {
		t.Error("отсутствует верхнеуровневый log")
	}
	inbounds := asSlice(t, root["inbounds"], "inbounds")
	outbounds := asSlice(t, root["outbounds"], "outbounds")
	endpoints := asSlice(t, root["endpoints"], "endpoints")
	routes := root["route"].(map[string]any)
	rules := asSlice(t, routes["rules"], "route.rules")

	if len(inbounds) != len(nodes) {
		t.Errorf("inbounds = %d, want %d", len(inbounds), len(nodes))
	}
	if len(rules) != len(nodes) {
		t.Errorf("rules = %d, want %d", len(rules), len(nodes))
	}
	// 10 нод, из них 2 endpoint (wg/awg) и 8 outbound.
	if len(endpoints) != 2 {
		t.Errorf("endpoints = %d, want 2", len(endpoints))
	}
	if len(outbounds) != 8 {
		t.Errorf("outbounds = %d, want 8", len(outbounds))
	}

	// У каждого inbound — mixed и правильный порт; правила ссылаются на теги.
	for i, in := range inbounds {
		m := in.(map[string]any)
		if m["type"] != "mixed" {
			t.Errorf("inbound[%d] type=%v, want mixed", i, m["type"])
		}
		if m["listen"] != "127.0.0.1" {
			t.Errorf("inbound[%d] listen=%v", i, m["listen"])
		}
		if int(m["listen_port"].(float64)) != nodes[i].LocalPort {
			t.Errorf("inbound[%d] port=%v, want %d", i, m["listen_port"], nodes[i].LocalPort)
		}
	}
	for i, r := range rules {
		rm := r.(map[string]any)
		wantIn := "in-" + nodes[i].Tag
		wantOut := "out-" + nodes[i].Tag
		ins := asSlice(t, rm["inbound"], "rule.inbound")
		if len(ins) != 1 || ins[0] != wantIn {
			t.Errorf("rule[%d] inbound=%v, want [%s]", i, rm["inbound"], wantIn)
		}
		if rm["outbound"] != wantOut {
			t.Errorf("rule[%d] outbound=%v, want %s", i, rm["outbound"], wantOut)
		}
	}

	// В outbounds нет wireguard/amneziawg.
	for _, ob := range outbounds {
		typ := ob.(map[string]any)["type"]
		if typ == "wireguard" || typ == "amneziawg" {
			t.Errorf("wg/awg не должны быть outbound, найден type=%v", typ)
		}
	}

	// WG endpoint.
	wgEP := findByTag(endpoints, "out-wg")
	if wgEP == nil {
		t.Fatal("не найден endpoint out-wg")
	}
	if wgEP["type"] != "wireguard" {
		t.Errorf("wg endpoint type=%v", wgEP["type"])
	}
	if wgEP["private_key"] != testWGPriv {
		t.Error("wg private_key не совпадает")
	}
	addrs := asSlice(t, wgEP["address"], "wg.address")
	if addrs[0] != "10.66.66.2/32" {
		t.Errorf("wg address=%v", addrs)
	}
	peers := asSlice(t, wgEP["peers"], "wg.peers")
	peer := peers[0].(map[string]any)
	if peer["public_key"] != testWGPub || peer["pre_shared_key"] != testWGPSK {
		t.Error("wg peer ключи не совпадают")
	}
	if peer["address"] != "wg.example.com" || int(peer["port"].(float64)) != 51820 {
		t.Errorf("wg peer endpoint=%v:%v", peer["address"], peer["port"])
	}
	reserved := asSlice(t, peer["reserved"], "peer.reserved")
	if len(reserved) != 3 || int(reserved[0].(float64)) != 1 {
		t.Errorf("reserved=%v", reserved)
	}

	// AWG endpoint: AWG-параметры в корне, без вложенного "amnezia".
	awgEP := findByTag(endpoints, "out-awg")
	if awgEP == nil {
		t.Fatal("не найден endpoint out-awg")
	}
	if awgEP["type"] != "wireguard" {
		t.Errorf("awg endpoint type=%v (реальная схема lx использует wireguard + root-поля)", awgEP["type"])
	}
	if _, ok := awgEP["amnezia"]; ok {
		t.Error("вложенный объект amnezia не поддерживается схемой sing-box-lx 1.14 (unknown field)")
	}
	for _, key := range []string{"jc", "jmin", "jmax", "s1", "s2", "h1", "h2", "h3", "h4", "i1", "i2", "i3", "i4", "i5"} {
		if _, ok := awgEP[key]; !ok {
			t.Errorf("awg endpoint лишён корневого поля %q", key)
		}
	}
	if int(awgEP["jc"].(float64)) != 4 || awgEP["h1"] != "100-200" || awgEP["i1"] != "<b 0x1234>" {
		t.Errorf("awg поля искажены: jc=%v h1=%v i1=%v", awgEP["jc"], awgEP["h1"], awgEP["i1"])
	}

	// VLESS Reality + xhttp.
	vr := findByTag(outbounds, "out-vless-reality")
	if vr == nil {
		t.Fatal("не найден outbound out-vless-reality")
	}
	if vr["type"] != "vless" || vr["flow"] != "xtls-rprx-vision" {
		t.Errorf("vless type/flow = %v / %v", vr["type"], vr["flow"])
	}
	tls := vr["tls"].(map[string]any)
	if tls["enabled"] != true || tls["server_name"] != "www.microsoft.com" {
		t.Errorf("tls базовые поля = %#v", tls)
	}
	utls := tls["utls"].(map[string]any)
	if utls["enabled"] != true || utls["fingerprint"] != "chrome" {
		t.Errorf("utls = %#v", utls)
	}
	reality := tls["reality"].(map[string]any)
	if reality["enabled"] != true ||
		reality["public_key"] != "xN1Z3rJ8pQ2vK9mT4wY6bH0cF5aD7eG2iUoP3sR1tW8" ||
		reality["short_id"] != "0123abcd" {
		t.Errorf("reality = %#v", reality)
	}
	tr := vr["transport"].(map[string]any)
	if tr["type"] != "xhttp" || tr["path"] != "/xhttp" {
		t.Errorf("xhttp transport = %#v", tr)
	}

	// Прочие типы присутствуют.
	for _, wantType := range []string{"vmess", "trojan", "shadowsocks", "hysteria2", "tuic", "masque"} {
		found := false
		for _, ob := range outbounds {
			if ob.(map[string]any)["type"] == wantType {
				found = true
			}
		}
		if !found {
			t.Errorf("в outbounds отсутствует тип %q", wantType)
		}
	}
}

func TestBuildConfigOfficialFlavorGuards(t *testing.T) {
	// awg запрещён в official.
	awgOnly := []*Node{{Tag: "a", Protocol: "awg", Server: "h", Port: 1, AWG: &AWGParams{JC: 1}}}
	if _, err := BuildConfig(awgOnly, ConfigOptions{Flavor: FlavorOfficial}); err == nil {
		t.Error("official + awg должен вернуть ошибку")
	}

	// xhttp запрещён в official.
	xhttpNode := []*Node{{Tag: "x", Protocol: "vless", Server: "h", Port: 443, Network: "xhttp"}}
	if _, err := BuildConfig(xhttpNode, ConfigOptions{Flavor: FlavorOfficial}); err == nil {
		t.Error("official + xhttp должен вернуть ошибку")
	}

	// masque запрещён в official.
	masqueNode := []*Node{{Tag: "m", Protocol: "masque", Server: "h", Port: 443}}
	if _, err := BuildConfig(masqueNode, ConfigOptions{Flavor: FlavorOfficial}); err == nil {
		t.Error("official + masque должен вернуть ошибку")
	}

	// Ошибка должна указывать на sing-box-lx.
	_, err := BuildConfig(awgOnly, ConfigOptions{Flavor: FlavorOfficial})
	if err != nil && !contains(err.Error(), "sing-box-lx") {
		t.Errorf("ошибка должна упоминать sing-box-lx, получено: %v", err)
	}

	// wg и обычные протоколы официальным ядром поддерживаются — ошибки нет.
	officialOK := []*Node{
		{Tag: "ss", Protocol: "ss", Server: "h", Port: 8388, Method: "aes-256-gcm", Password: "p"},
		{Tag: "wg", Protocol: "wg", Server: "w", Port: 51820, PrivateKey: testWGPriv, PublicKey: testWGPub, LocalAddress: []string{"10.0.0.2/32"}},
	}
	if _, err := BuildConfig(officialOK, ConfigOptions{Flavor: FlavorOfficial}); err != nil {
		t.Errorf("official + ss/wg не должен ошибаться: %v", err)
	}
}

func TestBuildConfigRecordFragment(t *testing.T) {
	nodes := []*Node{{
		Tag: "r", Protocol: "vless", Server: "h", Port: 443,
		TLS: true, Reality: &RealitySettings{Enabled: true, PublicKey: "pk", ShortID: "sid"},
	}}
	root := buildMap(t, nodes, ConfigOptions{Flavor: FlavorLX, RecordFragment: true})
	ob := asSlice(t, root["outbounds"], "outbounds")[0].(map[string]any)
	tls := ob["tls"].(map[string]any)
	if tls["record_fragment"] != true {
		t.Errorf("record_fragment должен быть true, tls=%#v", tls)
	}

	// Без флага поля нет.
	root2 := buildMap(t, nodes, ConfigOptions{Flavor: FlavorLX})
	ob2 := asSlice(t, root2["outbounds"], "outbounds")[0].(map[string]any)
	tls2 := ob2["tls"].(map[string]any)
	if _, ok := tls2["record_fragment"]; ok {
		t.Error("record_fragment не должен добавляться без опции")
	}
}

func TestBuildConfigEmptyAndDefaultFlavor(t *testing.T) {
	data, err := BuildConfig(nil, ConfigOptions{})
	if err != nil {
		t.Fatalf("пустой набор не должен давать ошибку: %v", err)
	}
	var root map[string]any
	if err := json.Unmarshal(data, &root); err != nil {
		t.Fatalf("пустой конфиг невалиден: %v", err)
	}
	if asSlice(t, root["inbounds"], "inbounds") == nil {
		t.Error("inbounds должен быть массивом")
	}
}

func TestBuildConfigUniqueTagsOnDuplicate(t *testing.T) {
	nodes := []*Node{
		{Tag: "same", Protocol: "ss", Server: "a", Port: 1, Method: "m", Password: "p"},
		{Tag: "same", Protocol: "ss", Server: "b", Port: 2, Method: "m", Password: "p"},
	}
	root := buildMap(t, nodes, ConfigOptions{Flavor: FlavorOfficial})
	rules := asSlice(t, root["route"].(map[string]any)["rules"], "rules")
	first := rules[0].(map[string]any)["outbound"]
	second := rules[1].(map[string]any)["outbound"]
	if first == second {
		t.Errorf("теги должны быть уникальными, оба = %v", first)
	}
}

// TestBuildConfig_RealBinaryCheck прогоняет сгенерированный конфиг через
// реальный `sing-box check`. По умолчанию пропускается; задайте переменные
// OCPOOL_SINGBOX_LX_BIN и/или OCPOOL_SINGBOX_OFFICIAL_BIN.
func TestBuildConfig_RealBinaryCheck(t *testing.T) {
	lxBin := os.Getenv("OCPOOL_SINGBOX_LX_BIN")
	offBin := os.Getenv("OCPOOL_SINGBOX_OFFICIAL_BIN")
	if lxBin == "" && offBin == "" {
		t.Skip("задайте OCPOOL_SINGBOX_LX_BIN/OCPOOL_SINGBOX_OFFICIAL_BIN для проверки реальным ядром")
	}

	dir := t.TempDir()

	if lxBin != "" {
		data, err := BuildConfig(allProtocolNodes(), ConfigOptions{Flavor: FlavorLX})
		if err != nil {
			t.Fatal(err)
		}
		cfgPath := filepath.Join(dir, "lx-config.json")
		if err := os.WriteFile(cfgPath, data, 0o600); err != nil {
			t.Fatal(err)
		}
		out, err := exec.Command(lxBin, "check", "-c", cfgPath).CombinedOutput()
		if err != nil {
			t.Fatalf("LX sing-box check не прошёл: %v\n%s", err, string(out))
		}
	}

	if offBin != "" {
		// Официальное ядро: без awg/masque/xhttp.
		var offNodes []*Node
		for _, n := range allProtocolNodes() {
			if n.Tag == "awg" || n.Tag == "masque" || n.Tag == "vless-reality" {
				continue
			}
			offNodes = append(offNodes, n)
		}
		data, err := BuildConfig(offNodes, ConfigOptions{Flavor: FlavorOfficial})
		if err != nil {
			t.Fatal(err)
		}
		cfgPath := filepath.Join(dir, "off-config.json")
		if err := os.WriteFile(cfgPath, data, 0o600); err != nil {
			t.Fatal(err)
		}
		out, err := exec.Command(offBin, "check", "-c", cfgPath).CombinedOutput()
		if err != nil {
			t.Fatalf("official sing-box check не прошёл: %v\n%s", err, string(out))
		}
	}
}

func contains(s, sub string) bool {
	return len(sub) == 0 || (len(s) >= len(sub) && indexOf(s, sub) >= 0)
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
