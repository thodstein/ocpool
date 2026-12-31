package config

import "testing"

func TestIsFreeModelID(t *testing.T) {
	cases := []struct {
		id   string
		want bool
	}{
		{"iceman-contributor-free", true},
		{"deepseek-v4.1-flash-free", true},
		{"  ICEMAN-CONTRIBUTOR-FREE ", true},
		{"iceman-free", true},
		{"deepseek-v4.1-flash", false},
		{"free-model", false},
		{"-free-model", false},
		{"", false},
		{"free", false},
	}
	for _, c := range cases {
		if got := IsFreeModelID(c.id); got != c.want {
			t.Errorf("IsFreeModelID(%q) = %v, ожидалось %v", c.id, got, c.want)
		}
	}
}

func TestSeedPoolsFreePool(t *testing.T) {
	seeds := SeedPools()
	if len(seeds) != 2 {
		t.Fatalf("ожидалось 2 встроенных пула, получено %d", len(seeds))
	}
	byID := map[string]PoolSeed{}
	for _, s := range seeds {
		byID[s.ID] = s
	}
	zen, ok := byID["zen"]
	if !ok {
		t.Fatal("нет встроенного пула zen")
	}
	if zen.UpstreamBase != FreePoolBaseURL {
		t.Fatalf("zen upstream = %q, ожидался %q", zen.UpstreamBase, FreePoolBaseURL)
	}
	if zen.UpstreamBase == LegacyZenBaseURL {
		t.Fatal("zen не должен указывать на нерабочий legacy-эндпоинт")
	}
	if !zen.FreeOnly {
		t.Fatal("zen должен быть пулом только бесплатных моделей (free_only)")
	}
	if !zen.DefaultPool {
		t.Fatal("zen должен быть пулом по умолчанию (фри-пул по кругу)")
	}
	if zen.Strategy != "strict_round_robin" {
		t.Fatalf("zen strategy = %q, ожидался strict_round_robin", zen.Strategy)
	}
	goPool, ok := byID["go"]
	if !ok {
		t.Fatal("нет встроенного пула go")
	}
	if goPool.FreeOnly {
		t.Fatal("пул go не должен быть free_only")
	}
	if goPool.DefaultPool {
		t.Fatal("пул go не должен быть пулом по умолчанию")
	}
}
