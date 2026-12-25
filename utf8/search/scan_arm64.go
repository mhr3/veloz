//go:build arm64 && !noasm

package search

// hasScanKernel reports whether there is a scan kernel for what
// analyzeNeedle picked.
func hasScanKernel(script uint8) bool {
	return scriptASCII <= script && script <= scriptASCIIAlarm
}

// scanString runs the scan kernel of a script over a string. The
// calls are direct ones for the needle not to escape.
func scanString(script uint8, haystack string, needle *needleWindow) int {
	switch script {
	case scriptASCII:
		return scanASCIINeonString(haystack, needle)
	case scriptASCIIAlarm:
		return scanASCIIAlarmNeonString(haystack, needle)
	case scriptWesternEurope:
		return scanWesternEuropeNeonString(haystack, needle)
	case scriptCentralEurope:
		return scanCentralEuropeNeonString(haystack, needle)
	case scriptCyrillic:
		return scanCyrillicNeonString(haystack, needle)
	case scriptGreek:
		return scanGreekNeonString(haystack, needle)
	case scriptArmenian:
		return scanArmenianNeonString(haystack, needle)
	case scriptVietnamese:
		return scanVietnameseNeonString(haystack, needle)
	default:
		return scanGeorgianNeonString(haystack, needle)
	}
}

// scanBytes is scanString for a []byte.
func scanBytes(script uint8, haystack []byte, needle *needleWindow) int {
	switch script {
	case scriptASCII:
		return scanASCIINeon(haystack, needle)
	case scriptASCIIAlarm:
		return scanASCIIAlarmNeon(haystack, needle)
	case scriptWesternEurope:
		return scanWesternEuropeNeon(haystack, needle)
	case scriptCentralEurope:
		return scanCentralEuropeNeon(haystack, needle)
	case scriptCyrillic:
		return scanCyrillicNeon(haystack, needle)
	case scriptGreek:
		return scanGreekNeon(haystack, needle)
	case scriptArmenian:
		return scanArmenianNeon(haystack, needle)
	case scriptVietnamese:
		return scanVietnameseNeon(haystack, needle)
	default:
		return scanGeorgianNeon(haystack, needle)
	}
}

// hasCaselessKernel reports whether there is the kernel for a needle without
// a case.
func hasCaselessKernel() bool {
	return true
}

// scanCaseless runs the kernel for a needle without a case over a string.
func scanCaseless(haystack string, probes *needleProbes) int {
	return scanCaselessNeonString(haystack, probes)
}

// hasProbeKernel reports whether there is the probe kernel.
func hasProbeKernel() bool {
	return true
}

// scanProbes runs the probe kernel over a string.
func scanProbes(haystack string, probes *maskedProbes) int {
	return scanProbesNeonString(haystack, probes)
}

// scanProbesBytes is scanProbes for a []byte.
func scanProbesBytes(haystack []byte, probes *maskedProbes) int {
	return scanProbesNeon(haystack, probes)
}
