package daemon

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"vetra/internal/core"
	"vetra/internal/packet"
)

type remembered struct {
	Key  string
	Plan core.Plan
}
type Preferences struct {
	Enabled  bool
	Config   core.Config
	Salt     string
	Networks []remembered
}

func Defaults() Preferences {
	salt := make([]byte, 24)
	if _, err := rand.Read(salt); err != nil {
		panic(err)
	}
	return Preferences{Config: core.Defaults(), Salt: hex.EncodeToString(salt)}
}

const preferences = core.Runtime + "/settings.json"

func Load() (Preferences, error) {
	data, err := os.ReadFile(preferences)
	if errors.Is(err, os.ErrNotExist) {
		return Defaults(), nil
	}
	if err != nil {
		return Preferences{}, err
	}
	var p Preferences
	if err = json.Unmarshal(data, &p); err != nil {
		return Preferences{}, err
	}
	if p.Config, err = p.Config.Validate(); err != nil {
		return Preferences{}, err
	}
	if len(p.Salt) != 48 || len(p.Networks) > 12 {
		return Preferences{}, errors.New("invalid preference store")
	}
	return p, nil
}
func Save(p Preferences) error {
	data, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return packet.WriteFile(preferences, data, 0600)
}
func (p Preferences) key(n packet.Network) string {
	digest := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%s|%s", p.Salt, n.Device, n.Gateway, n.Router)))
	return hex.EncodeToString(digest[:16])
}
func (p Preferences) For(n packet.Network) core.Plan {
	if p.Config.Auto {
		key := p.key(n)
		for _, saved := range p.Networks {
			if saved.Key == key && saved.Plan.Valid() {
				return saved.Plan
			}
		}
	}
	return p.Config.Plan
}
func (p *Preferences) remember(n packet.Network, plan core.Plan) bool {
	if !p.Config.Auto {
		return false
	}
	key := p.key(n)
	if len(p.Networks) > 0 && p.Networks[0] == (remembered{key, plan}) {
		return false
	}
	history := slices.DeleteFunc(slices.Clone(p.Networks), func(old remembered) bool { return old.Key == key })
	p.Networks = append([]remembered{{key, plan}}, history[:min(len(history), 11)]...)
	return true
}
