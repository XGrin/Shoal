package main

import (
	"os"
	"path/filepath"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/egoist/mygo"
)

type mygoSecretStore struct {
	mod mygo.SecretsModule
}

func (s mygoSecretStore) Set(key string, value []byte) error { return s.mod.Set(key, value) }
func (s mygoSecretStore) Get(key string) ([]byte, error)     { return s.mod.Get(key) }
func (s mygoSecretStore) Delete(key string) error            { return s.mod.Delete(key) }

func platformAppDataDir() string {
	dir, err := mygo.App.Path(mygo.PathUserData)
	if err != nil || dir == "" {
		if cfg, cerr := os.UserConfigDir(); cerr == nil && cfg != "" {
			dir = filepath.Join(cfg, "shoal-client")
		}
	}
	return dir
}

func newPlatformHostStore() *client.HostStore {
	return client.NewHostStore(platformAppDataDir(), mygoSecretStore{
		mod: mygo.Secrets.Service("dev.shoal.app"),
	})
}

func newPlatformPrefsStore() *client.PrefsStore {
	return client.NewPrefsStore(platformAppDataDir())
}
