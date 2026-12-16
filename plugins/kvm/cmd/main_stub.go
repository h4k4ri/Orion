//go:build !libvirt

package main

import "log"

var fatalFunc = log.Fatal

func main() {
	fatalFunc("kvm plugin requires the libvirt build tag and libvirt/pkg-config dependencies; build with -tags libvirt")
}
