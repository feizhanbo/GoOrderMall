package redis

import "testing"

func TestVersion(t *testing.T) {
	for version, want := range map[string]bool{"5.0.14": true, "5.0.13": false, "7.2.0": true, "bad": false} {
		if SupportedVersion("# Server\r\nredis_version:"+version+"\r\n") != want {
			t.Fatal(version)
		}
	}
}
