//go:build !windows

package main

func acquireDaemonSingleInstance() (release func(), alreadyRunning bool, err error) {
	return func() {}, false, nil
}
