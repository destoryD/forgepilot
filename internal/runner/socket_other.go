//go:build !linux

package runner

import (
	"errors"
	"net"
)

func listen(string) (net.Listener, func(), error) {
	return nil, nil, errors.New("the Docker runner sidecar requires Linux")
}
