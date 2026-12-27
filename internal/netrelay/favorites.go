package netrelay

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"lanremote/internal/discovery"
)

// Favorites remember trusted addresses, not permission to connect. The order
// controls the manual shortlist only. No background probes or failover.
type Favorite struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Host     string `json:"host"`
	Port     uint16 `json:"port"`
	DeviceID string `json:"deviceId,omitempty"`
	Network  string `json:"network"`
}

type FavoriteView struct {
	Favorite
	Unavailable string `json:"unavailable,omitempty"`
}

type FavoriteEdit struct {
	Action   string `json:"action"`
	ID       string `json:"id"`
	Name     string `json:"name"`
	Endpoint string `json:"endpoint"`
}

const maxFavorites = 24

func (f Favorite) config() Config {
	return Config{Mode: "client", System: true, Host: f.Host, Port: f.Port, DeviceID: f.DeviceID, Network: f.Network}
}

func (f Favorite) matches(c Config) bool {
	return c.Host == f.Host && c.Port == f.Port && c.DeviceID == f.DeviceID && c.Network == f.Network
}

func (f Favorite) unavailable(devices []discovery.Device, nets []Network) string {
	c := f.config()
	if n, ok := directNetwork(c.endpoint().Addr(), nets); !ok || n.ID != f.Network {
		return "不在原局域网"
	}
	if !matchesDevice(c, devices, true) {
		return "请核对设备身份和地址"
	}
	return ""
}

func FavoriteViews(favorites []Favorite, devices []discovery.Device, nets []Network) []FavoriteView {
	rows := make([]FavoriteView, 0, len(favorites))
	for _, f := range favorites {
		rows = append(rows, FavoriteView{Favorite: f, Unavailable: f.unavailable(devices, nets)})
	}
	return rows
}

var errFavorites = errors.New("收藏的出口已变化或不可用，请刷新后核对")

func ParseFavorites(data []byte) ([]Favorite, error) {
	var list []Favorite
	if len(data) > 32<<10 || json.Unmarshal(data, &list) != nil || len(list) > maxFavorites {
		return nil, errFavorites
	}
	ids := map[string]bool{}
	for _, f := range list {
		_, err := hex.DecodeString(f.Network)
		if len(f.ID) < 20 || len(f.ID) > 64 || ids[f.ID] || f.config().Validate() != nil || err != nil || len(f.Network) != 64 ||
			utf8.RuneCountInString(f.Name) > 32 || strings.IndexFunc(f.Name, unicode.IsControl) >= 0 {
			return nil, errFavorites
		}
		ids[f.ID] = true
	}
	return list, nil
}

func (m *Manager) EditFavorites(list []Favorite, req FavoriteEdit) ([]Favorite, error) {
	next := slices.Clone(list)
	if req.Action == "add" {
		if !m.Active() || m.frozen || m.suspended || !m.online || m.verification != "ok" ||
			req.Endpoint != m.config.endpoint().String() || req.ID != "" || m.proxy.Check() != nil {
			return nil, errors.New("请先验证当前出口，再将其加入收藏")
		}
		name := strings.TrimSpace(req.Name)
		if utf8.RuneCountInString(name) > 32 || strings.IndexFunc(name, unicode.IsControl) >= 0 {
			return nil, errors.New("请使用不超过 32 个字的出口名称")
		}
		for i, f := range next {
			if f.matches(m.config) {
				next[i].Name = name
				return next, nil
			}
		}
		if len(next) >= maxFavorites {
			return nil, errors.New("最多收藏 24 个出口，请先移除不再使用的出口")
		}
		c := m.config
		return append(next, Favorite{ID: rand.Text(), Name: name, Host: c.Host, Port: c.Port, Network: c.Network, DeviceID: c.DeviceID}), nil
	}
	i := slices.IndexFunc(next, func(f Favorite) bool { return f.ID == req.ID })
	if i < 0 || req.Endpoint != "" || req.Name != "" {
		return nil, errFavorites
	}
	switch {
	case req.Action == "remove":
		next = slices.Delete(next, i, i+1)
	case req.Action == "up" && i > 0:
		next[i-1], next[i] = next[i], next[i-1]
	case req.Action == "down" && i+1 < len(next):
		next[i+1], next[i] = next[i], next[i+1]
	default:
		return nil, errFavorites
	}
	return next, nil
}

// Authenticate the saved tuple by looking it up locally. Never accept a LAN
// identity supplied by the web form as proof a favorite is still in range.
func BindFavorite(c *Config, favorites []Favorite, devices []discovery.Device, nets []Network) error {
	for _, f := range favorites {
		if c.FavoriteID != f.ID {
			continue
		}
		c.Network = f.Network
		if f.matches(*c) && f.unavailable(LANDevices(devices, nets), nets) == "" {
			return nil
		}
	}
	return errFavorites
}
