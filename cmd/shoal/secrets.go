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

func newPlatformHostStore() *client.HostStore {
	dir, err := mygo.App.Path(mygo.PathUserData)
	if err != nil || dir == "" {
		if cfg, cerr := os.UserConfigDir(); cerr == nil && cfg != "" {
			dir = filepath.Join(cfg, "shoal-client")
		}
	}
	return client.NewHostStore(dir, mygoSecretStore{
		mod: mygo.Secrets.Service("dev.shoal.app"),
	})
}
