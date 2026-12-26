//go:build !kitehop_testkeys

package main

import "github.com/kitehop-app/kitehop/internal/keystore"

func openKeys(_ string) (keystore.Store, error) { return keystore.Open() }
