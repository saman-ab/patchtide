// Package runtimes knows which packages and binaries belong to a programming
// language runtime, and which part of a version number is its release branch.
package runtimes

import (
	"regexp"
	"strings"
)

// Runtime describes one language.
type Runtime struct {
	Key   string // name used in the configuration
	Label string
	// EOLProduct is the product name on endoflife.date, or "" if release
	// branches do not apply.
	EOLProduct string

	depth int // number of version components that name a branch
	// pinned matches packages that carry the branch in their name, such as
	// php8.3-fpm. They can never move to another branch.
	pinned *regexp.Regexp
	// floating matches packages whose branch is only in the version, such as
	// nodejs. An update may move them to a new branch.
	floating *regexp.Regexp

	binary      *regexp.Regexp
	versionArgs []string
	version     *regexp.Regexp
}

func re(s string) *regexp.Regexp { return regexp.MustCompile(s) }

// All lists the supported runtimes.
var All = []*Runtime{
	{
		Key: "php", Label: "PHP", EOLProduct: "php", depth: 2,
		pinned:      re(`^(libapache2-mod-|lib)?php\d+(\.\d+)?(-.+)?$`),
		floating:    re(`^php(-(cli|fpm|cgi|common|opcache|mbstring|xml|pdo|gd|intl|bcmath|soap|embedded|devel|mysqlnd|pgsql|process|ldap|gmp|dba|dbg|odbc|snmp|enchant|ffi|sodium))?$`),
		binary:      re(`^php(\d\.\d|\d\d)?$`),
		versionArgs: []string{"-n", "-v"},
		version:     re(`PHP (\d+\.\d+\.\d+)`),
	},
	{
		Key: "python", Label: "Python", EOLProduct: "python", depth: 2,
		pinned:      re(`^(lib)?python3\.?\d+(-(minimal|stdlib|dev|devel|libs|venv|distutils|full|tkinter|idle|lib2to3|gdbm|testsuite))?(t64)?$`),
		floating:    re(`^(platform-|lib)?python3(-(minimal|stdlib|dev|devel|libs|venv|tkinter|pycache-pyc.*|pyc))?$`),
		binary:      re(`^python3(\.\d+)?$`),
		versionArgs: []string{"-I", "-V"},
		version:     re(`Python (\d+\.\d+\.\d+)`),
	},
	{
		Key: "nodejs", Label: "Node.js", EOLProduct: "nodejs", depth: 1,
		pinned:      re(`^(nodejs\d+|libnode\d+)(-.+)?$`),
		floating:    re(`^(nodejs(-(libs|devel|dev|full-i18n|docs|npm|current))?|npm)$`),
		binary:      re(`^node(js)?$`),
		versionArgs: []string{"--version"},
		version:     re(`v(\d+\.\d+\.\d+)`),
	},
	{
		Key: "ruby", Label: "Ruby", EOLProduct: "ruby", depth: 2,
		pinned:      re(`^(lib)?ruby\d+\.\d+(-.+)?$`),
		floating:    re(`^ruby(-(libs|devel|dev|default-gems|full))?$`),
		binary:      re(`^ruby(\d+\.\d+)?$`),
		versionArgs: []string{"--disable=gems", "--version"},
		version:     re(`ruby (\d+\.\d+\.\d+)`),
	},
	{
		Key: "java", Label: "Java", EOLProduct: "eclipse-temurin", depth: 1,
		pinned:      re(`^(openjdk-?\d+-.+|java-(\d+|1\.8\.0)-.+|temurin-\d+-(jre|jdk)|zulu-?\d+-.+|msopenjdk-\d+)$`),
		binary:      re(`^java$`),
		versionArgs: []string{"-version"},
		version:     re(`version "(\d+[\d._]*)`),
	},
	{
		Key: "go", Label: "Go", EOLProduct: "go", depth: 2,
		pinned:      re(`^golang-\d+\.\d+(-.+)?$`),
		floating:    re(`^(golang(-(bin|src|go|race|shared))?|go)$`),
		binary:      re(`^go$`),
		versionArgs: []string{"version"},
		version:     re(`go(\d+\.\d+(\.\d+)?)`),
	},
	{
		Key: "perl", Label: "Perl", EOLProduct: "perl", depth: 2,
		pinned:      re(`^(libperl5\.\d+(t64)?|perl-modules-5\.\d+)$`),
		floating:    re(`^perl(-(base|libs|interpreter|devel|dev|core))?$`),
		binary:      re(`^perl$`),
		versionArgs: []string{"-e", `printf "perl %vd", $^V`},
		version:     re(`perl (\d+\.\d+\.\d+)`),
	},
	{
		Key: "dotnet", Label: ".NET", EOLProduct: "dotnet", depth: 2,
		pinned:      re(`^(dotnet\d*|aspnetcore\d*|netstandard)-.+-?\d+\.\d+$|^(dotnet|aspnetcore)\d+-.+$`),
		floating:    re(`^dotnet-host$`),
		binary:      re(`^dotnet$`),
		versionArgs: []string{"--list-runtimes"},
		version:     re(`Microsoft\.NETCore\.App (\d+\.\d+\.\d+)`),
	},
	{
		Key: "erlang", Label: "Erlang/OTP", EOLProduct: "erlang", depth: 1,
		pinned:      re(`^erlang\d+(-.+)?$`),
		floating:    re(`^erlang(-(base|erts|kernel|stdlib|crypto|ssl|ssh|public-key|public_key|inets|mnesia|runtime-tools|syntax-tools|xmerl|asn1|compiler|dev|nox))?$`),
		binary:      re(`^erl$`),
		versionArgs: []string{"-noshell", "-eval", `io:format("OTP ~s", [erlang:system_info(otp_release)]), halt().`},
		version:     re(`OTP (\d+)`),
	},
	{
		Key: "rust", Label: "Rust", depth: 1,
		pinned:      re(`^(rustc|cargo)-\d+\.\d+$`),
		floating:    re(`^(rust|rustc|cargo|rust-std-static|libstd-rust.*)$`),
		binary:      re(`^rustc$`),
		versionArgs: []string{"--version"},
		version:     re(`rustc (\d+\.\d+\.\d+)`),
	},
}

// ByKey returns the runtime with that key, or nil.
func ByKey(key string) *Runtime {
	for _, r := range All {
		if r.Key == key {
			return r
		}
	}
	return nil
}

// Match finds the runtime a package belongs to. pinned is true when the package
// name fixes the branch.
func Match(pkg string) (r *Runtime, pinned bool) {
	for _, r := range All {
		if r.pinned.MatchString(pkg) {
			return r, true
		}
		if r.floating != nil && r.floating.MatchString(pkg) {
			return r, false
		}
	}
	return nil, false
}

var (
	epoch   = re(`^\d+:`)
	numbers = re(`^\d+(\.\d+)*`)
)

// Branch returns the release branch of a package or upstream version:
// "2:8.3.6-0ubuntu1" is 8.3 for PHP, "v20.11.1" is 20 for Node.js.
func (r *Runtime) Branch(version string) string {
	v := epoch.ReplaceAllString(version, "")
	v = strings.TrimPrefix(strings.TrimPrefix(v, "go"), "v")
	parts := strings.Split(numbers.FindString(v), ".")
	if r.Key == "java" && parts[0] == "1" && len(parts) > 1 {
		parts = parts[1:] // Java 8 calls itself 1.8
	}
	if len(parts) > r.depth {
		parts = parts[:r.depth]
	}
	return strings.Join(parts, ".")
}

// BranchChanged reports whether an update leaves the release branch. Versions
// that do not name a branch, such as 2:94 of Debian's php-common, never do.
func (r *Runtime) BranchChanged(from, to string) bool {
	a, b := r.Branch(from), r.Branch(to)
	complete := func(s string) bool { return s != "" && strings.Count(s, ".") == r.depth-1 }
	return complete(a) && complete(b) && a != b
}

// Compare orders two plain dotted versions such as 1.22.3 and 1.22.10.
func Compare(a, b string) int {
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(pa) || i < len(pb); i++ {
		x, y := component(pa, i), component(pb, i)
		if len(x) != len(y) {
			return cmpInt(len(x), len(y))
		}
		if c := strings.Compare(x, y); c != 0 {
			return c
		}
	}
	return 0
}

func component(parts []string, i int) string {
	if i >= len(parts) {
		return ""
	}
	return strings.TrimLeft(parts[i], "0")
}

func cmpInt(a, b int) int {
	if a < b {
		return -1
	}
	return 1
}
