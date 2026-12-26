package voice

import (
	"errors"
	"fmt"
)

// validate holds a whole configuration, as the tests build one (several providers, the tools switch, a default), to
// having an upstream, each of them sound: the built-in's check of its old format, which the package's Merge has no
// use for (its only source is the settings form).
func (c *Config) validate() error {
	if len(c.Providers) == 0 {
		return errors.New("config: no providers")
	}
	if err := c.validateArchive(); err != nil {
		return err
	}
	c.validateSTT()
	c.validateTTS()
	c.validateAvatar()
	seen := map[string]bool{}
	for i := range c.Providers {
		p := &c.Providers[i]
		if _, ok := normalizeSpeechFormat(p.STTFormat); !ok {
			c.Warnings = append(c.Warnings, WarnSTTFormat)
		}
		if _, ok := normalizeSpeechFormat(p.TTSFormat); !ok {
			c.Warnings = append(c.Warnings, WarnTTSFormat)
		}
		c.validateProviderChat(p)
		if err := p.validate(); err != nil {
			return err
		}
		if seen[p.ID] {
			return fmt.Errorf("config: provider %s twice", p.ID)
		}
		seen[p.ID] = true
	}
	c.attachPipelineEndpoints()
	return nil
}
