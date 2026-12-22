//go:build !unix

package cli

func lockFile(string) (func(), error) { return func() {}, nil }
