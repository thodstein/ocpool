package api

import (
	"net/http"
	"sort"
	"time"

	"ocpool/internal/crypto"
	"ocpool/internal/storage"
	"ocpool/internal/version"
)

func (s *Server) handleVersion(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{
		"version":    s.deps.Version,
		"commit":     version.Commit,
		"build_date": version.BuildDate,
	})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Password string `json:"password"`
	}
	if err := decodeLenient(r, &body); err != nil {
		writeError(w, 400, "некорректный JSON")
		return
	}
	hash, _ := s.deps.Store.GetSetting(r.Context(), storage.SettingAdminPassword, "")
	if hash == "" {
		// Пароль не задан — вход не требуется.
		writeJSON(w, 200, map[string]any{"token": "", "auth_required": false})
		return
	}
	if crypto.HashSecret(body.Password) != hash {
		writeError(w, 401, "неверный пароль")
		return
	}
	writeJSON(w, 200, map[string]any{"token": s.issueSession(), "auth_required": true})
}

func (s *Server) handleDashboard(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	st := s.deps.Store
	now := time.Now().UTC()

	stats := storage.DashboardStats{Version: s.deps.Version}
	stats.UptimeSec = int64(time.Since(s.startedAt).Seconds())

	pools, err := st.ListPools(ctx)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}

	runtime := s.deps.Engine.RuntimeSnapshot()
	var ttfbValues []float64

	for _, p := range pools {
		accs, err := st.ListAccounts(ctx, p.ID)
		if err != nil {
			continue
		}
		pd := storage.PoolDashboard{
			PoolID: p.ID, Name: p.Name, Strategy: p.Strategy,
			HedgeEnabled: p.HedgeEnabled, Default: p.IsDefault,
			WindowLimit: p.RPMSoftLimitDefault,
		}
		for _, a := range accs {
			stats.TotalAccounts++
			switch a.State {
			case storage.StateActive, storage.StateSoftRPM:
				stats.ActiveAccounts++
				pd.ActiveAccounts++
			case storage.StateDraining:
				stats.DrainingAccounts++
			case storage.StateCooldownRate, storage.StateCooldownQuota,
				storage.StateCooldownFreeTier, storage.StateCooldownTransient,
				storage.StateCooldownProxy:
				stats.CooldownAccounts++
			}
			pd.TotalAccounts++
			if a.EWMATTFBMs > 0 {
				ttfbValues = append(ttfbValues, a.EWMATTFBMs)
			}
			if rt, ok := runtime[a.ID]; ok {
				pd.CurrentRPM += rt.WindowRequests
			}
		}
		pd.MedianTTFBMs = medianFloat(ttfbValuesForPool(accs))
		if pd.WindowLimit == 0 {
			// Автообучение: показываем максимум learned_rpm по пулу как ориентир.
			learned := 0
			for _, a := range accs {
				if a.LearnedRPMLimit > learned {
					learned = a.LearnedRPMLimit
				}
			}
			pd.WindowLimit = learned
		}
		stats.Pools = append(stats.Pools, pd)
	}

	// Агрегаты журнала за 24 часа.
	if ls, err := st.StatsSince(ctx, now.Add(-24*time.Hour)); err == nil {
		stats.Requests24h = ls.Requests24h
		stats.RPM24h = ls.Requests24h
		stats.MedianTTFBMs = ls.MedianTTFB
		stats.AvgTTFBMs = ls.AvgTTFB
		stats.TotalTokens24h = ls.Tokens24h
	}
	stats.CurrentRPM = s.deps.Engine.PoolCurrentRPM("")

	m := s.deps.Engine.Metrics().Snapshot()
	stats.Saved429 = m.Saved429
	stats.FailoverRescues = m.FailoverRescues

	// Статус sing-box.
	if s.deps.Singbox != nil {
		sb := s.deps.Singbox.Status()
		stats.Singbox = storage.SingboxDashboard{
			Installed: sb.Installed, Running: sb.Running,
			Flavor: sb.Flavor, Version: sb.Version,
		}
	}

	writeJSON(w, 200, stats)
}

func medianFloat(vals []float64) float64 {
	if len(vals) == 0 {
		return 0
	}
	cp := append([]float64(nil), vals...)
	sort.Float64s(cp)
	return cp[len(cp)/2]
}

func ttfbValuesForPool(accs []*storage.Account) []float64 {
	var out []float64
	for _, a := range accs {
		if a.EWMATTFBMs > 0 {
			out = append(out, a.EWMATTFBMs)
		}
	}
	return out
}
