package utf8

func ValidString(s string) bool {
	return utf8_valid_range(s)
}
