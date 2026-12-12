package main

import "regexp"

type keyStatus int

const (
	keyMissing keyStatus = iota
	keyInvalid
	keyReady
)

var (
	keyFormat    = regexp.MustCompile(`^[0-9a-fA-F]{64}$`)
	deviceFormat = regexp.MustCompile(`^dev_[0-9a-f]{12}$`)
)

func checkKey(value string) keyStatus {
	if value == "" {
		return keyMissing
	}
	if !keyFormat.MatchString(value) {
		return keyInvalid
	}
	return keyReady
}
