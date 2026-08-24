// Package config хранит пользовательские настройки узла LanChat.
//
// Файл лежит в %AppData%\lanchat\config.json (Windows) или
// ~/.config/lanchat/config.json (Linux). При первом запуске создаётся
// со случайным «кодом сети» — его надо совпасть на обоих компах.
package config

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

const (
	DefaultUIPort        = 8848
	DefaultPeerPort      = 8849
	DefaultDiscoveryPort = 45888
)

type Config struct {
	// ID уникален для узла и не меняется — по нему отличаем «своё» сообщение.
	ID string `json:"id"`
	// Name показывается в чате как отправитель.
	Name string `json:"name"`
	// Secret — общий код сети. Совпадает на всех узлах, иначе они друг друга
	// не видят. По сети передаётся только HMAC от него, не он сам.
	Secret string `json:"secret"`
	// AutoSync: копирование на одном компе кладёт текст в буфер другого.
	AutoSync bool `json:"auto_sync"`
	// Beep: короткий звук на входящее сообщение.
	Beep bool `json:"beep"`
	// DownloadDir — куда падают принятые файлы.
	DownloadDir string `json:"download_dir"`
	// MaxClipBytes — не синхронизировать буфер больше этого размера.
	MaxClipBytes int `json:"max_clip_bytes"`

	UIPort        int `json:"ui_port"`
	PeerPort      int `json:"peer_port"`
	DiscoveryPort int `json:"discovery_port"`

	mu   sync.RWMutex
	path string
}

// Dir возвращает каталог конфигурации, создавая его при необходимости.
func Dir() string {
	base, err := os.UserConfigDir()
	if err != nil || base == "" {
		home, _ := os.UserHomeDir()
		base = filepath.Join(home, ".config")
	}
	dir := filepath.Join(base, "lanchat")
	_ = os.MkdirAll(dir, 0o700)
	return dir
}

func defaultDownloadDir() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return filepath.Join(Dir(), "downloads")
	}
	return filepath.Join(home, "Downloads", "LanChat")
}

func randHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		// crypto/rand на поддерживаемых ОС не падает; если всё же — пусть
		// узел не стартует с предсказуемым секретом.
		panic("lanchat: не удалось получить случайные байты: " + err.Error())
	}
	return hex.EncodeToString(b)
}

// Load читает конфиг с диска, дописывая недостающие поля значениями по
// умолчанию. Отсутствующий файл — не ошибка, это первый запуск.
func Load() (*Config, error) {
	path := filepath.Join(Dir(), "config.json")
	c := &Config{path: path}

	if data, err := os.ReadFile(path); err == nil {
		if err := json.Unmarshal(data, c); err != nil {
			return nil, err
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}

	dirty := false
	if c.ID == "" {
		c.ID, dirty = randHex(8), true
	}
	if c.Name == "" {
		host, _ := os.Hostname()
		if host == "" {
			host = "node"
		}
		c.Name, dirty = host, true
	}
	if c.Secret == "" {
		// Короткий, но 80 бит энтропии — руками такой не переберёшь,
		// а глазами с другого компа перенести ещё реально.
		c.Secret, dirty = randHex(10), true
	}
	if c.DownloadDir == "" {
		c.DownloadDir, dirty = defaultDownloadDir(), true
	}
	if c.MaxClipBytes <= 0 {
		c.MaxClipBytes, dirty = 1<<20, true
	}
	if c.UIPort == 0 {
		c.UIPort, dirty = DefaultUIPort, true
	}
	if c.PeerPort == 0 {
		c.PeerPort, dirty = DefaultPeerPort, true
	}
	if c.DiscoveryPort == 0 {
		c.DiscoveryPort, dirty = DefaultDiscoveryPort, true
	}

	if dirty {
		if err := c.Save(); err != nil {
			return nil, err
		}
	}
	return c, nil
}

// Save атомарно перезаписывает config.json.
func (c *Config) Save() error {
	c.mu.RLock()
	data, err := json.MarshalIndent(c, "", "  ")
	path := c.path
	c.mu.RUnlock()
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func (c *Config) Get() Config {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return Config{
		ID: c.ID, Name: c.Name, Secret: c.Secret,
		AutoSync: c.AutoSync, Beep: c.Beep,
		DownloadDir: c.DownloadDir, MaxClipBytes: c.MaxClipBytes,
		UIPort: c.UIPort, PeerPort: c.PeerPort, DiscoveryPort: c.DiscoveryPort,
	}
}

func (c *Config) SecretValue() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.Secret
}

func (c *Config) NameValue() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.Name
}

func (c *Config) AutoSyncValue() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.AutoSync
}

func (c *Config) SetAutoSync(v bool) {
	c.mu.Lock()
	c.AutoSync = v
	c.mu.Unlock()
	_ = c.Save()
}

func (c *Config) BeepValue() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.Beep
}

func (c *Config) DownloadDirValue() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.DownloadDir
}

// Update меняет пользовательские поля (то, что редактируется в UI).
// Пустая строка = «оставить как было», чтобы форма могла слать частичный набор.
func (c *Config) Update(name, secret, downloadDir string, autoSync, beep bool) {
	c.mu.Lock()
	if s := strings.TrimSpace(name); s != "" {
		c.Name = s
	}
	if s := strings.TrimSpace(secret); s != "" {
		c.Secret = s
	}
	if s := strings.TrimSpace(downloadDir); s != "" {
		c.DownloadDir = s
	}
	c.AutoSync = autoSync
	c.Beep = beep
	c.mu.Unlock()
	_ = c.Save()
}
