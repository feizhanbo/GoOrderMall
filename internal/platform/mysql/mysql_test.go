package mysql

import "testing"

func TestVersion(t *testing.T) {
	for version, want := range map[string]bool{"8.0.12": true, "8.0.12-community": true, "8.0.11": false, "5.7.36": false, "8.4.0": true, "10.3.0-MariaDB": false, "8": false, "bad": false} {
		if SupportedVersion(version) != want {
			t.Fatal(version)
		}
	}
}
