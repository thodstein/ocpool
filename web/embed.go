// Package web содержит встроенные через embed.FS оффлайн-ассеты Web UI OCPool.
// Все файлы фронтенда (HTML/CSS/JS/вендоры) вшиваются в ocpool.exe — внешние
// CDN в рантайме полностью отсутствуют (ТЗ п.2.1/4.8).
package web

import "embed"

// Content — встроенная файловая система фронтенда (корень — каталог web/).
//
//go:embed all:vendor index.html app.js styles.css
var Content embed.FS
