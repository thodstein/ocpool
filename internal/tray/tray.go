// Package tray — системный трей Windows (4 состояния иконки, меню стратегий,
// переключатель автозапуска, быстрые действия обновления).
package tray

// Status — снимок состояния для трея.
type Status struct {
	Healthy   bool
	LiveKeys  int
	TotalKeys int
	RPM       int
	Strategy  string
	Version   string
}

// StrategyOption — вариант стратегии в меню трея.
type StrategyOption struct {
	ID    string
	Label string
}

// Strategies — список стратегий ротации для подменю.
var Strategies = []StrategyOption{
	{"burst_sticky", "Макс. скорость (burst_sticky)"},
	{"sticky_failover", "Экономный кэш (sticky_failover)"},
	{"strict_round_robin", "Жёсткий круг (strict_round_robin)"},
	{"least_used", "Наименьшая нагрузка (least_used)"},
	{"weighted_cycle", "Взвешенный круг (weighted_cycle)"},
}

// Actions — колбэки приложения, вызываемые из меню трея.
type Actions struct {
	OpenUI           func()
	Quit             func()
	SwitchStrategy   func(strategy string)
	CheckUpdate      func()
	UpdateNow        func()
	AutostartEnabled func() bool
	SetAutostart     func(bool) error
	Status           func() Status
}
