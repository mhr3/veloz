//go:build amd64 && !noasm

package search

import "golang.org/x/sys/cpu"

// hasScanKernel reports whether there is a scan kernel for what
// analyzeNeedle picked.
func hasScanKernel(script uint8) bool {
	return cpu.X86.HasAVX2 && scriptASCII <= script && script <= scriptASCIIAlarm
}

// scanString runs the scan kernel of a script over a string. The
// calls are direct ones for the needle not to escape.
func scanString(script uint8, haystack string, needle *needleWindow) int {
	switch script {
	case scriptASCII:
		return scanASCIIAVX2String(haystack, needle)
	case scriptASCIIAlarm:
		return scanASCIIAlarmAVX2String(haystack, needle)
	case scriptWesternEurope:
		return scanWesternEuropeAVX2String(haystack, needle)
	case scriptCentralEurope:
		return scanCentralEuropeAVX2String(haystack, needle)
	case scriptCyrillic:
		return scanCyrillicAVX2String(haystack, needle)
	case scriptGreek:
		return scanGreekAVX2String(haystack, needle)
	case scriptArmenian:
		return scanArmenianAVX2String(haystack, needle)
	case scriptVietnamese:
		return scanVietnameseAVX2String(haystack, needle)
	default:
		return scanGeorgianAVX2String(haystack, needle)
	}
}

// scanBytes is scanString for a []byte.
func scanBytes(script uint8, haystack []byte, needle *needleWindow) int {
	switch script {
	case scriptASCII:
		return scanASCIIAVX2(haystack, needle)
	case scriptASCIIAlarm:
		return scanASCIIAlarmAVX2(haystack, needle)
	case scriptWesternEurope:
		return scanWesternEuropeAVX2(haystack, needle)
	case scriptCentralEurope:
		return scanCentralEuropeAVX2(haystack, needle)
	case scriptCyrillic:
		return scanCyrillicAVX2(haystack, needle)
	case scriptGreek:
		return scanGreekAVX2(haystack, needle)
	case scriptArmenian:
		return scanArmenianAVX2(haystack, needle)
	case scriptVietnamese:
		return scanVietnameseAVX2(haystack, needle)
	default:
		return scanGeorgianAVX2(haystack, needle)
	}
}

// hasCaselessKernel reports whether there is the kernel for a needle without
// a case.
func hasCaselessKernel() bool {
	return cpu.X86.HasAVX2
}

// scanCaseless runs the kernel for a needle without a case over a string.
func scanCaseless(haystack string, probes *needleProbes) int {
	return scanCaselessAVX2String(haystack, probes)
}

// hasProbeKernel reports whether there is the probe kernel.
func hasProbeKernel() bool {
	return cpu.X86.HasAVX2
}

// scanProbes runs the probe kernel over a string.
func scanProbes(haystack string, probes *maskedProbes) int {
	return scanProbesAVX2String(haystack, probes)
}

// scanProbesBytes is scanProbes for a []byte.
func scanProbesBytes(haystack []byte, probes *maskedProbes) int {
	return scanProbesAVX2(haystack, probes)
}
