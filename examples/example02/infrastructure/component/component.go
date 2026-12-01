package component

import (
	"errors"
	"log"
	"sync"
	"time"

	"example.com/ddd/timer/application"
	"example.com/ddd/timer/infrastructure/lockfree_timer"
	"gopkg.in/yaml.v3"
)

// SystemClock supplies the application clock at the composition boundary.
type SystemClock struct{}

func (SystemClock) Now() time.Time { return time.Now() }

// Object is configured before Init and must not be replaced while in use.
type Component struct {
	Object *application.Timer
	mu     sync.Mutex
}

func (d *Component) Init() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.Object == nil {
		return errors.New("timer component requires an object")
	}
	if err := d.Object.Init(); err != nil {
		return err
	}
	SetObject(d.Object)
	log.Print("[timer] initialized")
	return nil
}

// LoadLockfreeConfig decodes backend-specific settings at the composition boundary.
func LoadLockfreeConfig(data map[string]any) (lockfree_timer.Config, error) {
	var config lockfree_timer.Config
	value, ok := data["timer"]
	if !ok {
		return config, errors.New("missing timer configuration")
	}
	encoded, err := yaml.Marshal(value)
	if err != nil {
		return config, err
	}
	err = yaml.Unmarshal(encoded, &config)
	return config, err
}

func (d *Component) Close() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.Object != nil {
		d.Object.Close()
		ClearObject(d.Object)
	}
	d.Object = nil
	log.Print("[timer] closed")
}
