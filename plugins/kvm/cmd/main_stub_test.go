//go:build !libvirt

package main

import (
	"fmt"
	"strings"
	"testing"
)

func TestMainFailsWithoutLibvirt(t *testing.T) {
	var message string
	original := fatalFunc
	fatalFunc = func(v ...interface{}) {
		message = fmt.Sprint(v...)
	}
	t.Cleanup(func() { fatalFunc = original })

	main()

	if !strings.Contains(message, "libvirt build tag") || !strings.Contains(message, "kvm plugin requires") {
		t.Fatalf("message = %q", message)
	}
}
