//go:build !unix

package main

import "errors"

func lockJob(db, id string) (func(), error) {
	return nil, errors.New("checkpoint CLI requires Unix file locking")
}
