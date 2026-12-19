package config

import (
	"strconv"
	"strings"
)

const (
	MinimumExtensionVersion      = "0.4.10"
	ReportSchemaExtensionVersion = "0.4.11"
	ExpectedExtensionVersion     = "0.4.12"
)

type ExtensionVersionStatus uint8

const (
	ExtensionVersionUnknown ExtensionVersionStatus = iota
	ExtensionTooOld
	ExtensionBeforeReportSchema
	ExtensionBeforeBundle
	ExtensionCurrent
	ExtensionNewer
)

// CheckExtensionVersion classifies the HTTP handler version, not the 1C platform.
func CheckExtensionVersion(version string) ExtensionVersionStatus {
	order, ok := CompareExtensionVersions(version, MinimumExtensionVersion)
	if !ok {
		return ExtensionVersionUnknown
	}
	if order < 0 {
		return ExtensionTooOld
	}
	order, _ = CompareExtensionVersions(version, ReportSchemaExtensionVersion)
	if order < 0 {
		return ExtensionBeforeReportSchema
	}
	order, _ = CompareExtensionVersions(version, ExpectedExtensionVersion)
	switch {
	case order < 0:
		return ExtensionBeforeBundle
	case order > 0:
		return ExtensionNewer
	default:
		return ExtensionCurrent
	}
}

// CompareExtensionVersions orders two dotted numeric extension versions,
// returning -1, 0 or 1, and ok=false when either side is not a version at all.
//
// Components are compared as NUMBERS. Lexicographic order gets 0.4.10 < 0.4.9
// and 0.10.0 < 0.9.9 wrong, and those are ordinary version numbers, not corner
// cases. A missing trailing component counts as zero, so 1.2.3 and 1.2.3.0 are
// the same version.
//
// A suffix that is not part of the dotted number (a pre-release marker such as
// the "-beta" in 0.5.0-beta) is trimmed rather than rejected: refusing to parse
// it would turn a perfectly readable version into the "cannot tell" branch and
// produce an alarm about a healthy extension. Ordering ignores the suffix, which
// is imprecise between two pre-releases of one version and irrelevant here,
// where the question is only whether the installed extension reaches a floor.
func CompareExtensionVersions(a, b string) (int, bool) {
	an, aok := VersionComponents(a)
	bn, bok := VersionComponents(b)
	if !aok || !bok {
		return 0, false
	}
	for i := 0; i < len(an) || i < len(bn); i++ {
		var av, bv int
		if i < len(an) {
			av = an[i]
		}
		if i < len(bn) {
			bv = bn[i]
		}
		if av != bv {
			if av < bv {
				return -1, true
			}
			return 1, true
		}
	}
	return 0, true
}

// MaxVersionTextBytes bounds the ONE value the /version probe takes from the far
// side, both for parsing and for the log.
//
// It is not a style limit, it is a budget. The answer arrives under the client's
// response cap, 128 MiB by default (config.DefaultMaxResponseSizeMiB), and both
// things this code then does with the value scale with its length:
//
//   - VersionComponents splits it into components and keeps an int per
//     component. Measured on this repository before this bound: 1 MiB of "1."
//     pairs allocated 28.1 MiB, 4 MiB allocated 129.9 MiB, 16 MiB allocated
//     503.2 MiB, i.e. 28x to 32x, which puts a body at the cap in the gigabytes.
//     This runs on the probe goroutine, where running out of memory does not fail
//     one call, it takes the process down.
//   - the value is echoed into the log as "got", and openAppendLog restarts a log
//     file that has reached logRollAtBytes (8 MiB). One oversized answer would
//     therefore make the NEXT start discard the operator's whole history.
//
// The number is set against what a version actually is. The longest this
// repository produces or names are the bundled extension version and platform builds
// like 8.3.27.2130, eleven bytes; a pre-release suffix such as 0.5.0-beta adds a
// few more. 128 bytes is an order of magnitude above the longest of those and
// still one line in a log. A value over it is not shortened into a version, it is
// REFUSED, which routes it to the "cannot be ranked" outcome that already exists
// and already says the answer is not a version number.
const MaxVersionTextBytes = 128

// VersionComponents splits a dotted numeric version into its components,
// stopping at the first character that cannot belong to one. It reports false
// when there is no leading number at all, which is what an empty string, an
// HTML page or a foreign JSON body produces, and when the value is longer than
// MaxVersionTextBytes, which no version is.
//
// The length is checked FIRST, before any allocation. Checking it after the split
// would be checking it after the cost.
func VersionComponents(v string) ([]int, bool) {
	v = strings.TrimSpace(v)
	if v == "" || len(v) > MaxVersionTextBytes {
		return nil, false
	}
	// Cut any pre-release / build suffix: keep the leading run of digits and dots.
	end := strings.IndexFunc(v, func(r rune) bool {
		return r != '.' && (r < '0' || r > '9')
	})
	if end >= 0 {
		v = v[:end]
	}
	v = strings.TrimRight(v, ".")
	if v == "" {
		return nil, false
	}
	var out []int
	for _, part := range strings.Split(v, ".") {
		n, err := strconv.Atoi(part)
		if err != nil {
			return nil, false
		}
		out = append(out, n)
	}
	return out, true
}
