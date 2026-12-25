package main

import (
	"errors"
	"path/filepath"

	"github.com/openvandra/vandra/internal/node"
)

func (o nodeOptions) httpsConfig() (*node.HTTPSConfig, error) {
	listen, cert, key := *o.httpsListen, *o.tlsCert, *o.tlsKey
	if listen == "" && cert == "" && key == "" {
		return nil, nil
	}
	if listen == "" || cert == "" || key == "" {
		return nil, errors.New("--https-listen, --tls-cert and --tls-key must be set together")
	}
	cert, err := filepath.Abs(cert)
	if err != nil {
		return nil, err
	}
	key, err = filepath.Abs(key)
	if err != nil {
		return nil, err
	}
	return &node.HTTPSConfig{Listen: listen, CertFile: cert, KeyFile: key}, nil
}
