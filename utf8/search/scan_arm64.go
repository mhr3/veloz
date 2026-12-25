//go:build arm64 && !noasm

package search

// hasScanKernel reports whether there is a scan kernel for what
// analyzeNeedle picked.
func hasScanKernel(script scriptID) bool {
	return scriptASCII <= script && script <= scriptASCIIAlarm
}

// scanKernel runs the scan kernel of a script over a text. The calls are
// direct ones for the needle not to escape.
func scanKernel(script scriptID, haystack string, needle *needleWindow) int {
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

// scanCaseless runs the kernel for a needle without a case over a text.
func scanCaseless(haystack string, probes *needleProbes) int {
	return scanCaselessNeon(haystack, probes)
}

// hasProbeKernel reports whether there is the probe kernel.
func hasProbeKernel() bool {
	return true
}

// scanProbes runs the probe kernel over a text.
func scanProbes(haystack string, probes *maskedProbes) int {
	return scanProbesNeon(haystack, probes)
}
