package network

import "os"

const InternetSharingName = "Internet sharing (NAT)"

const internetHelper = "/usr/bin/slirp4netns"

func InternetSharingInstalled() bool {
	info, err := os.Stat(internetHelper)
	return err == nil && info.Mode().IsRegular() && info.Mode()&0111 != 0
}
