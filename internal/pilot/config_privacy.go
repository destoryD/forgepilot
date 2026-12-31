package pilot

import (
	"errors"
	"reflect"

	"forgepilot/internal/agent"
)

// Never include a field name, offending value, key origin or provider in
// this error. Some ordinary configuration errors interpolate field values.
var ErrConfigCredential = errors.New("配置中包含已加载的模型密钥，请移除后重试")

// Keys and pools are populated before the engine is shared. Environment
// variable names in a configuration are never resolved during a preview.
func (e *Engine) containsModelCredential(s string) bool {
	if s == "" {
		return false
	}
	if client, ok := e.models.(*agent.Client); ok && client != nil && client.ContainsCredential(s) {
		return true
	}
	for _, key := range e.providerKeys {
		if (&agent.Client{APIKey: key}).ContainsCredential(s) {
			return true
		}
	}
	for _, pool := range e.providerPools {
		if (&agent.Client{KeyPool: pool}).ContainsCredential(s) {
			return true
		}
	}
	return false
}

// Walk the typed export, not its JSON text. Escapes have already been
// decoded, and structural field names cannot match short credentials.
// Config is acyclic. Do not walk Engine, task input or credential storage.
func (e *Engine) configCollision(v reflect.Value) bool {
	switch v.Kind() {
	case reflect.String:
		return e.containsModelCredential(v.String())
	case reflect.Pointer, reflect.Interface:
		return !v.IsNil() && e.configCollision(v.Elem())
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			f := v.Type().Field(i)
			if f.IsExported() && f.Tag.Get("json") != "-" && e.configCollision(v.Field(i)) {
				return true
			}
		}
	case reflect.Array, reflect.Slice:
		for i := 0; i < v.Len(); i++ {
			if e.configCollision(v.Index(i)) {
				return true
			}
		}
	case reflect.Map:
		it := v.MapRange()
		for it.Next() {
			if e.configCollision(it.Key()) || e.configCollision(it.Value()) {
				return true
			}
		}
	}
	return false
}

// ValidateConfig is the credential-aware entry point for configuration
// submitted to, or loaded by, the control service. Offline checks need no keys.
func (e *Engine) ValidateConfig(c Config) error {
	if e.configCollision(reflect.ValueOf(c)) {
		return ErrConfigCredential
	}
	return c.Validate()
}

// Offline configuration and the setup wizard may run without mounted keys.
// Startup and deployment checks must reject missing SDK gateway credentials.
func (e *Engine) validateDeployment(c Config) error {
	if err := e.ValidateConfig(c); err != nil || c.Mode != "live" {
		return err
	}
	if c.Protocol == agent.ProtocolAgentSDK {
		base, _ := e.models.(*agent.Client)
		if base == nil || agent.ValidateSDKKey(base.APIKey) != nil {
			return errors.New("agent_sdk 需要默认模型密钥")
		}
	}
	for _, p := range c.Providers {
		if p.Protocol == agent.ProtocolAgentSDK && agent.ValidateSDKKey(e.providerKeys[p.ID]) != nil {
			return errors.New("agent_sdk 服务商需要独立密钥")
		}
	}
	return nil
}

// CheckDeployment uses the startup credential guards without opening,
// locking or recovering a data volume.
func CheckDeployment(c Config, m Models, keys map[string]string, pools map[string]*agent.KeyPool) error {
	e := &Engine{models: m}
	e.SetProviderKeys(keys)
	e.SetProviderPools(pools)
	return e.validateDeployment(c)
}
