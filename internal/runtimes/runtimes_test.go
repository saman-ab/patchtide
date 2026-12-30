package runtimes

import "testing"

func TestMatch(t *testing.T) {
	for _, tc := range []struct {
		pkg, key string
		pinned   bool
	}{
		// Debian and Ubuntu
		{"php8.3-fpm", "php", true},
		{"php8.3", "php", true},
		{"libapache2-mod-php8.3", "php", true},
		{"php-cli", "php", false},
		{"python3", "python", false},
		{"python3.12-minimal", "python", true},
		{"libpython3.12t64", "python", true},
		{"libpython3-stdlib", "python", false},
		{"nodejs", "nodejs", false},
		{"libnode115", "nodejs", true},
		{"ruby3.2", "ruby", true},
		{"libruby3.2", "ruby", true},
		{"openjdk-17-jre-headless", "java", true},
		{"golang-1.22-go", "go", true},
		{"perl-base", "perl", false},
		{"libperl5.36", "perl", true},
		{"perl-modules-5.36", "perl", true},
		{"dotnet-runtime-8.0", "dotnet", true},
		{"aspnetcore-runtime-8.0", "dotnet", true},
		{"erlang-base", "erlang", false},
		{"rustc", "rust", false},
		// Fedora and RHEL
		{"php-fpm", "php", false},
		{"php83-php-fpm", "php", true},
		{"python3-libs", "python", false},
		{"python3.11-libs", "python", true},
		{"java-17-openjdk-headless", "java", true},
		{"java-1.8.0-openjdk", "java", true},
		{"golang-bin", "go", false},
		// Alpine
		{"php83-fpm", "php", true},
		{"openjdk17-jre-headless", "java", true},
		{"go", "go", false},
		{"dotnet8-runtime", "dotnet", true},
	} {
		r, pinned := Match(tc.pkg)
		if r == nil || r.Key != tc.key || pinned != tc.pinned {
			t.Errorf("Match(%s) = %v, %v", tc.pkg, r, pinned)
		}
	}
	for _, pkg := range []string{
		"python3-requests", "python3-apt", "phpmyadmin", "php-pecl-redis5", "nginx", "openssl",
		"golang-github-foo-dev", "perl-Error", "libnode-dev", "ruby-rack", "java-common", "google-chrome", "rustup", "mongodb",
	} {
		if r, _ := Match(pkg); r != nil {
			t.Errorf("%s must not count as %s", pkg, r.Label)
		}
	}
}

func TestBranch(t *testing.T) {
	for _, tc := range []struct{ key, version, want string }{
		{"php", "8.3.6-0ubuntu0.24.04.5", "8.3"},
		{"php", "2:8.3+93ubuntu2", "8.3"},
		{"nodejs", "v20.11.1", "20"},
		{"nodejs", "1:20.18.2-1.el9", "20"},
		{"python", "3.11.2-1+b1", "3.11"},
		{"go", "go1.22.3", "1.22"},
		{"java", "17.0.12+7-1~deb12u1", "17"},
		{"java", "1.8.0.422.b05-2.el9", "8"},
		{"java", "8u422-b05-1", "8"},
		{"erlang", "26", "26"},
	} {
		if got := ByKey(tc.key).Branch(tc.version); got != tc.want {
			t.Errorf("%s branch of %s = %q, want %q", tc.key, tc.version, got, tc.want)
		}
	}
}

func TestBranchChanged(t *testing.T) {
	for _, tc := range []struct {
		key, from, to string
		want          bool
	}{
		{"nodejs", "20.11.0-1nodesource1", "20.12.0-1nodesource1", false},
		{"nodejs", "20.11.0-1nodesource1", "22.1.0-1nodesource1", true},
		{"python", "3.11.9-1", "3.12.1-1", true},
		{"php", "2:8.3+94", "2:8.4+95", true},
		{"php", "2:94+0", "2:95+0", false}, // php-common has no branch
	} {
		if got := ByKey(tc.key).BranchChanged(tc.from, tc.to); got != tc.want {
			t.Errorf("%s %s -> %s: changed = %v", tc.key, tc.from, tc.to, got)
		}
	}
}

func TestCompare(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want int
	}{
		{"1.22.3", "1.22.10", -1},
		{"1.22", "1.22.0", 0},
		{"1.22", "1.22.1", -1},
		{"20.9.0", "20.10.0", -1},
		{"20.10.0", "20.10.0", 0},
		{"2.0", "1.9.9", 1},
	} {
		if got := Compare(tc.a, tc.b); got != tc.want {
			t.Errorf("Compare(%s, %s) = %d", tc.a, tc.b, got)
		}
	}
}

func TestBinaryNames(t *testing.T) {
	for name, key := range map[string]string{
		"php": "php", "php8.3": "php", "php83": "php", "python3.12": "python", "node": "nodejs",
		"nodejs": "nodejs", "ruby3.2": "ruby", "java": "java", "go": "go", "perl": "perl",
	} {
		if r := byBinary(name); r == nil || r.Key != key {
			t.Errorf("%s is not recognised as %s", name, key)
		}
	}
	for _, name := range []string{"python3.12-config", "php-config", "phpize", "gofmt", "perlbug", "javac"} {
		if r := byBinary(name); r != nil {
			t.Errorf("%s must not count as %s", name, r.Label)
		}
	}
}
