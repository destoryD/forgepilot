package main

import (
	"fmt"
	"path/filepath"

	"forgepilot/internal/agent"
	"forgepilot/internal/pilot"
)

// Names are deployment-only settings. In Compose the same literal name may
// identify a read-only file in the API's mounted secret directory. Do not
// log OS errors here as they can include an operator-supplied path.
func modelKeyPools(c pilot.Config, dir, primary string, keys map[string]string) (map[string]*agent.KeyPool, error) {
	if c.Mode != "live" || len(c.ModelKeyEnvs) == 0 {
		return nil, nil
	}
	if err := c.ValidateModelKeyEnvs(); err != nil {
		return nil, err
	}
	pools := make(map[string]*agent.KeyPool, len(c.ModelKeyEnvs))
	for id, names := range c.ModelKeyEnvs {
		first := primary
		if id != "default" {
			first = keys[id]
		}
		if first == "" {
			return nil, fmt.Errorf("模型服务商 %s 配置多密钥时必须提供主密钥", id)
		}
		extras := make([]string, 0, len(names))
		for i, name := range names {
			key, err := readSecret(name, filepath.Join(dir, name))
			if err != nil || key == "" {
				return nil, fmt.Errorf("模型服务商 %s 第 %d 把密钥缺失或无效，请核对变量和密钥文件", id, i+2)
			}
			extras = append(extras, key)
		}
		pool, err := agent.NewKeyPool(first, extras)
		if err != nil {
			return nil, fmt.Errorf("模型服务商 %s 的密钥无效或重复，每把需 8 至 65536 字节可打印 ASCII 且不含空格", id)
		}
		pools[id] = pool
	}
	return pools, nil
}
