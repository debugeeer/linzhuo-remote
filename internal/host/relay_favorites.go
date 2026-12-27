package host

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"

	"lanremote/internal/netrelay"
)

const relayFavoritesName = "netrelay-favorites.json"

func (r *relayRuntime) loadFavorites() {
	const failed = "无法读取出口收藏，已保留原文件。请检查配置目录和权限。"
	path, err := desktopPreferencePath(relayFavoritesName)
	if err != nil {
		r.favoriteError = failed
		return
	}
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > 32<<10 {
		r.favoriteError = failed
		return
	}
	f, err := os.Open(path)
	if err != nil {
		r.favoriteError = failed
		return
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 32<<10+1))
	if err != nil {
		r.favoriteError = failed
		return
	}
	r.favorites, err = netrelay.ParseFavorites(data)
	if err != nil {
		r.favoriteError = failed
	}
}

func (d *Desktop) EditRelayFavorites(ctx context.Context, req netrelay.FavoriteEdit) (netrelay.Status, error) {
	r := &d.relay
	r.mu.Lock()
	if !r.enabled.Load() || r.closed || r.client == nil || r.maintenance || r.favoriteError != "" || ctx.Err() != nil {
		r.mu.Unlock()
		return netrelay.Status{}, errors.New("当前无法修改出口收藏")
	}
	next, err := r.client.EditFavorites(r.favorites, req)
	if err == nil {
		data, encodeErr := json.Marshal(next)
		if encodeErr != nil || len(data) > 32<<10 || saveDesktopPreference(relayFavoritesName, string(data)) != nil {
			err = errors.New("无法保存出口收藏，请检查配置目录权限")
		} else {
			r.favorites = next
		}
	}
	r.mu.Unlock()
	if err != nil {
		return netrelay.Status{}, err
	}
	return d.Relay(ctx, nil)
}
