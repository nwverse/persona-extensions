package main

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// readActiveNickname reads the legacy aliyunpan CLI config's active account
// nickname. It is used only as a fallback for doctor/whoami when the CLI has
// its own login; the primary login is the direct official passport flow.
func readActiveNickname(configDir string) (string, error) {
	raw, err := os.ReadFile(filepath.Join(configDir, "aliyunpan_config.json"))
	if err != nil {
		return "", err
	}
	var cfg struct {
		ActiveUID string `json:"activeUID"`
		UserList  []struct {
			UserID   string `json:"userId"`
			Nickname string `json:"nickname"`
		} `json:"userList"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return "", err
	}
	for _, u := range cfg.UserList {
		if cfg.ActiveUID == "" || u.UserID == cfg.ActiveUID {
			return u.Nickname, nil
		}
	}
	if len(cfg.UserList) > 0 {
		return cfg.UserList[0].Nickname, nil
	}
	return "", nil
}
