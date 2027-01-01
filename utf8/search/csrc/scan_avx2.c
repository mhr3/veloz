//go:build ignore

/**
 * x86-64 AVX2 scan kernels for the Unicode case-insensitive substring search
 * that has its control flow in Go (scan.go).
 *
 * A kernel looks for the window of the needle that Go picked: it folds the
 * haystack 32 bytes at a time with the rules of one script and reports the
 * first place where the folded bytes are the window. It also reports the
 * first chunk with a character its fold does not do. Everything else is in
 * Go: the choice of the window, the check of what is around a candidate,
 * the characters a fold does not do, and the end of the haystack.
 *
 * The folds and the alarms of the scripts are after the ones of StringZilla
 * (include/stringzilla/utf8_uncased/haswell.h), with some of their rules
 * changed. The scan loop is new, and so is the ASCII kernel with an alarm.
 * An alarm also knows the folding the search is under: some characters need
 * it under the full folding alone.
 *
 * Portions derived from StringZilla v5.0.5
 * https://github.com/ashvardanian/StringZilla
 *
 * SPDX-License-Identifier: Apache-2.0
 */

#include <immintrin.h>
#include <stddef.h>
#include <stdint.h>

#define SZ_HELPER_INLINE static inline __attribute__((always_inline, unused))

/* needleWindow of scan.go */
typedef struct {
    uint64_t start;
    uint64_t length;
    uint8_t folded[16];
    uint8_t folded_length;
    uint8_t probe_second;
    uint8_t probe_third;
    uint8_t script;
    /*
     * What the alarm goes off for. For the kernel of a script, all ones under
     * the full folding and zero under the simple one. For the ASCII kernel
     * with an alarm, the bits of the characters that count.
     */
    uint32_t alarms;
} index_fold_window_t;

_Static_assert(sizeof(index_fold_window_t) == 40, "the window is not as scan.go has it");

/*
 * What a scan returns is a position in the haystack, times four, plus one of:
 */
#define INDEX_FOLD_SCAN_END 0       /* the position is the first one that was not looked at */
#define INDEX_FOLD_SCAN_CANDIDATE 1 /* the folded haystack is the window at the position */
#define INDEX_FOLD_SCAN_DANGER 2    /* the 32 bytes at the position have a character the fold does not do */

/* What the folds and the alarms are made of. */

/**
 *  @brief Detects bytes in the unsigned range [range_start, range_start + range_length).
 *      AVX2 has no unsigned byte compares, so `(x − start) ≤ limit` is realized as
 *      `min_epu8(x − start, limit) == x − start`: the wrap-around subtraction maps the range
 *      onto [0, limit] and `VPMINUB` + `VPCMPEQB` realize the unsigned `≤` in two single-uop
 *      instructions - cheaper and clearer than the sign-flip `VPXOR` + `VPCMPGTB` alternative.
 */
SZ_HELPER_INLINE __m256i sz_utf8_uncased_haswell_in_byte_range_(__m256i values_ymm, uint8_t range_start,
                                                                uint8_t range_length) {
    __m256i offsets_ymm = _mm256_sub_epi8(values_ymm, _mm256_set1_epi8((char)range_start));
    return _mm256_cmpeq_epi8(_mm256_min_epu8(offsets_ymm, _mm256_set1_epi8((char)(range_length - 1))), offsets_ymm);
}

/**
 *  @brief Shifts the 32 source bytes right by one lane, so lane `i` holds byte `i − 1`; lane 0
 *      receives zero. This is the vector-domain equivalent of Ice Lake's `k-mask << 1` idiom:
 *      a continuation byte at lane 0 whose lead sits in the previous chunk stays unfolded in
 *      BOTH ports, and such positions can never start a match anyway (the needle's folded
 *      window always begins with a full rune, never a continuation byte).
 *      AVX2 `VPALIGNR` works per 128-bit lane, so a `VPERM2I128` first materializes the carry.
 */
SZ_HELPER_INLINE __m256i sz_utf8_uncased_haswell_previous_bytes_(__m256i source_ymm) {
    __m256i carry_ymm = _mm256_permute2x128_si256(source_ymm, source_ymm, 0x08); // [zero, source.low]
    return _mm256_alignr_epi8(source_ymm, carry_ymm, 15);
}

/**
 *  @brief Shifts the 32 source bytes left by one lane, so lane `i` holds byte `i + 1`; lane 31
 *      receives zero. Vector-domain equivalent of Ice Lake's `k-mask >> 1`.
 */
SZ_HELPER_INLINE __m256i sz_utf8_uncased_haswell_next_bytes_(__m256i source_ymm) {
    __m256i carry_ymm = _mm256_permute2x128_si256(source_ymm, source_ymm, 0x81); // [source.high, zero]
    return _mm256_alignr_epi8(carry_ymm, source_ymm, 1);
}

/** @brief First N bits set, with the full-width case handled without an undefined shift. */
SZ_HELPER_INLINE uint32_t sz_utf8_uncased_haswell_mask_until_(size_t n) {
    return n >= 32 ? 0xFFFFFFFFu : (((uint32_t)1u << (unsigned)n) - 1u);
}

/**
 *  @brief Fold a YMM register using ASCII case folding rules.
 *  @sa sz_utf8_uncased_rune_ascii_invariant_k
 */
SZ_HELPER_INLINE __m256i sz_utf8_uncased_search_haswell_ascii_fold_ymm_(__m256i text_ymm) {
    // Only fold bytes in range A-Z; the masked add avoids `VPBLENDVB` (2 uops on Haswell)
    __m256i is_ascii_upper_ymm = sz_utf8_uncased_haswell_in_byte_range_(text_ymm, 'A', 26);
    return _mm256_add_epi8(text_ymm, _mm256_and_si256(is_ascii_upper_ymm, _mm256_set1_epi8(0x20)));
}

/* The fold and the alarm of each script. */

/**
 *  @brief Fold a YMM register using Western European case-folding rules.
 *  @sa sz_utf8_uncased_rune_safe_western_europe_k
 *
 *  Handles ASCII A-Z, the Latin-1 Supplement uppercase range 'À'-'Þ' (C3 80-9E → +0x20,
 *  excluding the caseless '×' C3 97), and 'ß' (U+00DF, C3 9F) → "ss" where BOTH bytes of the
 *  pair become 's' so the folded image matches the needle's "ss".
 */
SZ_HELPER_INLINE __m256i sz_utf8_uncased_search_haswell_western_europe_fold_ymm_(__m256i text_ymm) {
    __m256i result_ymm = sz_utf8_uncased_search_haswell_ascii_fold_ymm_(text_ymm);
    __m256i previous_bytes_ymm = sz_utf8_uncased_haswell_previous_bytes_(text_ymm);
    __m256i is_after_c3_ymm = _mm256_cmpeq_epi8(previous_bytes_ymm, _mm256_set1_epi8((char)0xC3));

    // 1. Handle Eszett: 'ß' (U+00DF, C3 9F) → "ss" (U+0073 U+0073, 73 73): the second-byte flag
    //    propagates one lane back to also rewrite the C3 lead
    __m256i is_eszett_second_ymm = _mm256_and_si256(is_after_c3_ymm,
                                                    _mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0x9F)));
    __m256i is_eszett_ymm = _mm256_or_si256(is_eszett_second_ymm,
                                            sz_utf8_uncased_haswell_next_bytes_(is_eszett_second_ymm));
    result_ymm = _mm256_or_si256(_mm256_andnot_si256(is_eszett_ymm, result_ymm),
                                 _mm256_and_si256(is_eszett_ymm, _mm256_set1_epi8('s')));

    // 2. Handle Latin-1 supplement uppercase letters (C3 80-9E) → add 0x20,
    //    excluding '×' (C3 97, no case variant) and 'ß' (C3 9F, already handled above)
    __m256i is_97_ymm = _mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0x97));
    __m256i is_latin1_upper_ymm = _mm256_and_si256(
        is_after_c3_ymm, _mm256_andnot_si256(_mm256_or_si256(is_eszett_second_ymm, is_97_ymm),
                                             sz_utf8_uncased_haswell_in_byte_range_(text_ymm, 0x80, 0x1F)));
    result_ymm = _mm256_add_epi8(result_ymm, _mm256_and_si256(is_latin1_upper_ymm, _mm256_set1_epi8(0x20)));
    return result_ymm;
}

/**
 *  @brief Alarm function for Western Europe danger zone detection.
 *
 *  Detects positions where danger characters occur that require special handling:
 *  - E1 BA 96-9E: 'ẖ'-'ẞ' all expand to ASCII-led sequences when folded; the third-byte
 *    qualification matters because the rest of E1 BA covers Vietnamese letters that fold
 *    in place - flagging them blanket-style would send dense Vietnamese text into the
 *    serial danger-zone scanner on every chunk
 *  - E2 84 AA/AB: 'K' (U+212A) → 'k' and 'Å' (U+212B) → 'å' (3 bytes → 1-2 bytes)
 *  - EF AC 80-86: Latin ligatures 'ﬀ'-'ﬆ' → ASCII pairs/triples
 *  - C5 BF: 'ſ' (U+017F) → 's' (2 bytes → 1 byte)
 *  - C5 B8: 'Ÿ' (U+0178) → 'ÿ' (C3 BF), crosses lead bytes
 *  - C3 9F: 'ß' (U+00DF) → "ss" (1 rune → 2 runes)
 *
 *  All pair tests run as scalar shift+AND over the compare movemasks - the same bit algebra
 *  as Ice Lake's k-masks, including the boundary behavior where a lead at lane 31 defers to
 *  the next (overlapping) chunk.
 */
/* `full_fold` is all ones under the full folding, and zero under the simple one */
SZ_HELPER_INLINE uint32_t sz_utf8_uncased_search_haswell_western_europe_alarm_ymm_(__m256i text_ymm,
                                                                                   uint32_t full_fold) {
    // Lead bytes (5 CMPEQ + movemask)
    uint32_t is_e1_mask = (uint32_t)_mm256_movemask_epi8(_mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0xE1)));
    uint32_t is_e2_mask = (uint32_t)_mm256_movemask_epi8(_mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0xE2)));
    uint32_t is_ef_mask = (uint32_t)_mm256_movemask_epi8(_mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0xEF)));
    uint32_t is_c5_mask = (uint32_t)_mm256_movemask_epi8(_mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0xC5)));
    uint32_t is_c3_mask = (uint32_t)_mm256_movemask_epi8(_mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0xC3)));

    // Second/third bytes (8 CMPEQ + movemask)
    uint32_t is_ba_mask = (uint32_t)_mm256_movemask_epi8(_mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0xBA)));
    uint32_t is_84_mask = (uint32_t)_mm256_movemask_epi8(_mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0x84)));
    uint32_t is_ac_mask = (uint32_t)_mm256_movemask_epi8(_mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0xAC)));
    uint32_t is_bf_mask = (uint32_t)_mm256_movemask_epi8(_mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0xBF)));
    uint32_t is_9f_mask = (uint32_t)_mm256_movemask_epi8(_mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0x9F)));
    uint32_t is_aa_mask = (uint32_t)_mm256_movemask_epi8(_mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0xAA)));
    uint32_t is_ab_mask = (uint32_t)_mm256_movemask_epi8(_mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0xAB)));
    uint32_t is_b8_mask = (uint32_t)_mm256_movemask_epi8(_mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0xB8)));

    // E1 BA is dangerous only when the third byte is 96-9E; the refinement is branched-over
    // since most non-Vietnamese text has no E1 BA pairs at all
    uint32_t is_e1_ba_danger_mask = (is_e1_mask << 1) & is_ba_mask;
    if (is_e1_ba_danger_mask) {
        uint32_t is_expanding_third_mask = (uint32_t)_mm256_movemask_epi8(
            sz_utf8_uncased_haswell_in_byte_range_(text_ymm, 0x96, 0x09));
        is_e1_ba_danger_mask &= is_expanding_third_mask >> 1;
    }

    // Danger mask construction (checking third bytes for E1 BA and E2 84 to avoid false positives)
    return is_e1_ba_danger_mask |                                                // Capital Sharp S & co (E1 BA 96-9E)
           ((is_e2_mask << 1) & is_84_mask & ((is_aa_mask | is_ab_mask) >> 1)) | // Kelvin/Angstrom (E2 84 AA/AB)
           ((is_ef_mask << 1) & is_ac_mask) |                                    // Ligatures (EF AC xx)
           ((is_c5_mask << 1) & is_bf_mask) |                                    // Long S (C5 BF)
           ((is_c5_mask << 1) & is_b8_mask) |                                    // 'Ÿ' (C5 B8) → 'ÿ' (C3 BF)
           // Sharp S (C3 9F), under the full folding alone: under the simple one it is equal to
           // itself and to its capital, and the window has "ss" for both, as the fold has for it
           ((is_c3_mask << 1) & is_9f_mask & full_fold);
}

/**
 *  @brief Fold a YMM register using Central European case-folding rules.
 *  @sa sz_utf8_uncased_rune_safe_central_europe_k
 *
 *  Latin-1 Supplement folds with +0x20 (C3 80-9E, except '×' C3 97); Latin Extended-A folds
 *  with +1 on a parity pattern that flips across sub-ranges:
 *  - C4 80-B7 (U+0100-U+0137): uppercase = EVEN second bytes
 *  - C4 B9-BD (U+0139-U+013D): uppercase = ODD ('Ĺ','Ļ','Ľ'); 'ĸ' (C4 B8) is caseless and
 *    'Ŀ' (C4 BF) folds across leads to 'ŀ' (C5 80), so it is routed through the alarm instead
 *  - C5 81-87 (U+0141-U+0147): uppercase = ODD ('Ł','Ń','Ņ','Ň')
 *  - C5 8A-B6 (U+014A-U+0176): uppercase = EVEN ('Ŋ'-'Ŷ')
 *  - C5 B9-BD (U+0179-U+017D): uppercase = ODD ('Ź','Ż','Ž')
 */
SZ_HELPER_INLINE __m256i sz_utf8_uncased_search_haswell_central_europe_fold_ymm_(__m256i text_ymm) {
    __m256i result_ymm = sz_utf8_uncased_search_haswell_ascii_fold_ymm_(text_ymm);
    __m256i previous_bytes_ymm = sz_utf8_uncased_haswell_previous_bytes_(text_ymm);
    __m256i is_after_c3_ymm = _mm256_cmpeq_epi8(previous_bytes_ymm, _mm256_set1_epi8((char)0xC3));
    __m256i is_after_c4_ymm = _mm256_cmpeq_epi8(previous_bytes_ymm, _mm256_set1_epi8((char)0xC4));
    __m256i is_after_c5_ymm = _mm256_cmpeq_epi8(previous_bytes_ymm, _mm256_set1_epi8((char)0xC5));

    // 1. Latin-1 Supplement: C3 80-9E → +0x20, except '×' (C3 97)
    __m256i is_latin1_upper_ymm = _mm256_and_si256(
        is_after_c3_ymm, _mm256_andnot_si256(_mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0x97)),
                                             sz_utf8_uncased_haswell_in_byte_range_(text_ymm, 0x80, 0x1F)));
    result_ymm = _mm256_add_epi8(result_ymm, _mm256_and_si256(is_latin1_upper_ymm, _mm256_set1_epi8(0x20)));

    // 2. Latin Extended-A: +1 on the parity sub-ranges; the codepoint's low bit equals the
    //    continuation byte's low bit, so byte parity stands in for codepoint parity
    __m256i is_odd_ymm = _mm256_cmpeq_epi8(_mm256_and_si256(text_ymm, _mm256_set1_epi8(0x01)), _mm256_set1_epi8(0x01));
    __m256i c4_ranges_ymm = _mm256_or_si256(
        _mm256_andnot_si256(is_odd_ymm, sz_utf8_uncased_haswell_in_byte_range_(text_ymm, 0x80, 0x38)), // C4 80-B7 even
        _mm256_and_si256(is_odd_ymm, sz_utf8_uncased_haswell_in_byte_range_(text_ymm, 0xB9, 0x05)));   // C4 B9-BD odd
    __m256i c5_ranges_ymm = _mm256_or_si256(
        _mm256_and_si256(is_odd_ymm,
                         _mm256_or_si256(sz_utf8_uncased_haswell_in_byte_range_(text_ymm, 0x81, 0x07),   // 81-87
                                         sz_utf8_uncased_haswell_in_byte_range_(text_ymm, 0xB9, 0x05))), // B9-BD
        _mm256_andnot_si256(is_odd_ymm, sz_utf8_uncased_haswell_in_byte_range_(text_ymm, 0x8A, 0x2D))); // C5 8A-B6 even
    __m256i fold_extended_ymm = _mm256_or_si256(_mm256_and_si256(is_after_c4_ymm, c4_ranges_ymm),
                                                _mm256_and_si256(is_after_c5_ymm, c5_ranges_ymm));
    result_ymm = _mm256_add_epi8(result_ymm, _mm256_and_si256(fold_extended_ymm, _mm256_set1_epi8(0x01)));
    return result_ymm;
}

/**
 *  @brief Alarm function for Central Europe danger zone detection.
 *
 *  Detects positions where danger characters occur that require special handling:
 *  - E2 84: 'K' Kelvin sign (E2 84 AA, 3 bytes → 1 byte)
 *  - C3 9F: 'ß' (U+00DF) → "ss" (1 rune → 2 runes)
 *  - C4 B0: 'İ' (U+0130) → "i̇" (2 bytes → 3 bytes)
 *  - C4 BF: 'Ŀ' (U+013F) → 'ŀ' (C5 80), crosses lead bytes
 *  - C5 BF: 'ſ' (U+017F) → 's' (2 bytes → 1 byte)
 *  - C5 B8: 'Ÿ' (U+0178) → 'ÿ' (C3 BF), crosses lead bytes
 *  - EF AC 80-86: Latin ligatures 'ﬀ'-'ﬆ' → ASCII pairs/triples
 */
/* `full_fold` is all ones under the full folding, and zero under the simple one */
SZ_HELPER_INLINE uint32_t sz_utf8_uncased_search_haswell_central_europe_alarm_ymm_(__m256i text_ymm,
                                                                                   uint32_t full_fold) {
    // Lead bytes (5 CMPEQ + movemask)
    uint32_t is_e2_mask = (uint32_t)_mm256_movemask_epi8(_mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0xE2)));
    uint32_t is_c3_mask = (uint32_t)_mm256_movemask_epi8(_mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0xC3)));
    uint32_t is_c4_mask = (uint32_t)_mm256_movemask_epi8(_mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0xC4)));
    uint32_t is_c5_mask = (uint32_t)_mm256_movemask_epi8(_mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0xC5)));
    uint32_t is_ef_mask = (uint32_t)_mm256_movemask_epi8(_mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0xEF)));

    // Second bytes (6 CMPEQ + movemask)
    uint32_t is_84_mask = (uint32_t)_mm256_movemask_epi8(_mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0x84)));
    uint32_t is_9f_mask = (uint32_t)_mm256_movemask_epi8(_mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0x9F)));
    uint32_t is_b0_mask = (uint32_t)_mm256_movemask_epi8(_mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0xB0)));
    uint32_t is_bf_mask = (uint32_t)_mm256_movemask_epi8(_mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0xBF)));
    uint32_t is_ac_mask = (uint32_t)_mm256_movemask_epi8(_mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0xAC)));
    uint32_t is_b8_mask = (uint32_t)_mm256_movemask_epi8(_mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0xB8)));

    // Danger mask construction
    // Sharp S and Dotted I under the full folding alone: under the simple one no other
    // character is equal to them, and no window has them
    return ((is_e2_mask << 1) & is_84_mask) |             // Kelvin (E2 84 AA)
           ((is_c3_mask << 1) & is_9f_mask & full_fold) | // Sharp S (C3 9F)
           ((is_c4_mask << 1) & is_b0_mask & full_fold) | // Dotted I (C4 B0)
           ((is_c4_mask << 1) & is_bf_mask) | // 'Ŀ' (C4 BF) → 'ŀ' (C5 80), crosses lead bytes
           ((is_c5_mask << 1) & is_bf_mask) | // Long S (C5 BF)
           ((is_c5_mask << 1) & is_b8_mask) | // 'Ÿ' (C5 B8) → 'ÿ' (C3 BF)
           ((is_ef_mask << 1) & is_ac_mask);  // Ligatures (EF AC xx)
}

/**
 *  @brief Fold a YMM register using Cyrillic case-folding rules.
 *  @sa sz_utf8_uncased_rune_safe_cyrillic_k
 *
 *  Basic Cyrillic has a clean high-nibble pattern on the second byte after a D0 lead:
 *  8x → +0x10 ('Ѐ'-'Џ' land in the D1 block), 9x → +0x20 ('А'-'П' stay under D0),
 *  Ax → −0x20 ('Р'-'Я' land in the D1 block), Bx → 0 (already lowercase). One `VPSHUFB`
 *  lookup replaces 3 range comparisons + 3 masked adds; the table is mirrored into both
 *  128-bit lanes since `VPSHUFB` works per lane. Extended Cyrillic (D2/D3) needles are
 *  BANNED at classification time, so only D0 continuations need folding.
 */
SZ_HELPER_INLINE __m256i sz_utf8_uncased_search_haswell_cyrillic_fold_ymm_(__m256i text_ymm) {
    __m256i result_ymm = sz_utf8_uncased_search_haswell_ascii_fold_ymm_(text_ymm);
    __m256i previous_bytes_ymm = sz_utf8_uncased_haswell_previous_bytes_(text_ymm);
    __m256i is_after_d0_ymm = _mm256_cmpeq_epi8(previous_bytes_ymm, _mm256_set1_epi8((char)0xD0));

    // Second-byte offsets keyed by the high nibble: 8 → +0x10, 9 → +0x20, A → −0x20 (0xE0)
    __m256i const cyrillic_offset_lut = _mm256_setr_epi8(              //
        0, 0, 0, 0, 0, 0, 0, 0, 0x10, 0x20, (char)0xE0, 0, 0, 0, 0, 0, //
        0, 0, 0, 0, 0, 0, 0, 0, 0x10, 0x20, (char)0xE0, 0, 0, 0, 0, 0);
    __m256i high_nibbles_ymm = _mm256_and_si256(_mm256_srli_epi16(text_ymm, 4), _mm256_set1_epi8(0x0F));
    __m256i offsets_ymm = _mm256_shuffle_epi8(cyrillic_offset_lut, high_nibbles_ymm);
    result_ymm = _mm256_add_epi8(result_ymm, _mm256_and_si256(is_after_d0_ymm, offsets_ymm));

    // Lead fixup: 'Ѐ'-'Џ' (seconds 80-8F) and 'Р'-'Я' (seconds A0-AF) have lowercase in the D1
    // block, so their D0 lead takes a masked +1; 'А'-'П' (seconds 90-9F) stay under D0
    __m256i next_bytes_ymm = sz_utf8_uncased_haswell_next_bytes_(text_ymm);
    __m256i is_d0_ymm = _mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0xD0));
    __m256i needs_d1_ymm = _mm256_and_si256(
        is_d0_ymm, _mm256_or_si256(sz_utf8_uncased_haswell_in_byte_range_(next_bytes_ymm, 0x80, 0x10),
                                   sz_utf8_uncased_haswell_in_byte_range_(next_bytes_ymm, 0xA0, 0x10)));
    result_ymm = _mm256_add_epi8(result_ymm, _mm256_and_si256(needs_d1_ymm, _mm256_set1_epi8(0x01)));
    return result_ymm;
}

/**
 *  @brief Alarm function for Cyrillic danger zone detection.
 *
 *  Basic Cyrillic itself never changes byte width when folded, and Extended Cyrillic needles
 *  (D2/D3 leads) are banned at needle-analysis time. The one haystack-side hazard is Cyrillic
 *  Extended-C: 'ᲀ'-'ᲈ' (U+1C80-1C88, E1 B2 80-88) fold INTO basic 2-byte Cyrillic letters
 *  ('в', 'д', 'о', 'с', 'т', 'ъ', 'ѣ'), so a 3-byte haystack character can match a 2-byte
 *  needle character and must go through the serial danger-zone scanner. The E1 B2 pair is
 *  absent from virtually all real Cyrillic text, so the third-byte refinement hides behind
 *  a branch and the hot path is two compares.
 */
SZ_HELPER_INLINE uint32_t sz_utf8_uncased_search_haswell_cyrillic_alarm_ymm_(__m256i text_ymm, uint32_t load_mask) {
    (void)load_mask; // Present for the shared `index_fold_alarm_t` signature
    uint32_t is_e1_mask = (uint32_t)_mm256_movemask_epi8(_mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0xE1)));
    uint32_t is_b2_mask = (uint32_t)_mm256_movemask_epi8(_mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0xB2)));
    uint32_t danger_mask = (is_e1_mask << 1) & is_b2_mask;
    if (danger_mask) {
        uint32_t is_folding_third_mask = (uint32_t)_mm256_movemask_epi8(
            sz_utf8_uncased_haswell_in_byte_range_(text_ymm, 0x80, 0x09));
        danger_mask &= is_folding_third_mask >> 1;
    }
    return danger_mask;
}

/**
 *  @brief Fold a YMM register using Armenian case-folding rules.
 *  @sa sz_utf8_uncased_rune_safe_armenian_k
 *
 *  Armenian uppercase spans two lead bytes and folds into three target blocks:
 *  - D4 B1-BF: 'Ա'-'Ձ' → D5 A1-AF 'ա'-'ձ' (second −0x10, lead D4 → D5)
 *  - D5 80-8F: 'Ղ'-'Տ' → D5 B0-BF 'ղ'-'տ' (second +0x30, lead unchanged)
 *  - D5 90-96: 'Ր'-'Ֆ' → D6 80-86 'ր'-'ֆ' (second −0x10, lead D5 → D6)
 *
 *  Both lead rewrites are a +1 increment (D4 → D5, D5 → D6), so the second-byte flags
 *  propagate one lane back through `next_bytes` and join the single merged offset add -
 *  all rule masks flag disjoint byte positions.
 */
SZ_HELPER_INLINE __m256i sz_utf8_uncased_search_haswell_armenian_fold_ymm_(__m256i text_ymm) {
    __m256i result_ymm = sz_utf8_uncased_search_haswell_ascii_fold_ymm_(text_ymm);
    __m256i previous_bytes_ymm = sz_utf8_uncased_haswell_previous_bytes_(text_ymm);
    __m256i is_after_d4_ymm = _mm256_cmpeq_epi8(previous_bytes_ymm, _mm256_set1_epi8((char)0xD4));
    __m256i is_after_d5_ymm = _mm256_cmpeq_epi8(previous_bytes_ymm, _mm256_set1_epi8((char)0xD5));

    // Second-byte classes. The range ends at BF: behind a D4 that is alone, a lead byte is
    // no second byte
    __m256i is_d4_upper_ymm = _mm256_and_si256(is_after_d4_ymm, //
                                               sz_utf8_uncased_haswell_in_byte_range_(text_ymm, 0xB1, 0x0F));
    __m256i is_d5_low_ymm = _mm256_and_si256(is_after_d5_ymm, //
                                             sz_utf8_uncased_haswell_in_byte_range_(text_ymm, 0x80, 0x10));
    __m256i is_d5_high_ymm = _mm256_and_si256(is_after_d5_ymm, //
                                              sz_utf8_uncased_haswell_in_byte_range_(text_ymm, 0x90, 0x07));

    // Both −0x10 classes also bump their lead by one block (D4 → D5, D5 → D6)
    __m256i is_minus_10_ymm = _mm256_or_si256(is_d4_upper_ymm, is_d5_high_ymm);
    __m256i lead_plus_one_ymm = sz_utf8_uncased_haswell_next_bytes_(is_minus_10_ymm);

    // Disjoint positions merge into ONE offset vector and a single add
    __m256i offsets_ymm = _mm256_and_si256(is_minus_10_ymm, _mm256_set1_epi8((char)0xF0));
    offsets_ymm = _mm256_or_si256(offsets_ymm, _mm256_and_si256(is_d5_low_ymm, _mm256_set1_epi8(0x30)));
    offsets_ymm = _mm256_or_si256(offsets_ymm, _mm256_and_si256(lead_plus_one_ymm, _mm256_set1_epi8(0x01)));
    return _mm256_add_epi8(result_ymm, offsets_ymm);
}

/**
 *  @brief Alarm function for Armenian danger zone detection.
 *
 *  Detects positions where danger characters occur that require special handling:
 *  - D6 87: 'և' (U+0587) → "եւ" (D5 A5 D6 82), the Ech-Yiwn ligature (2 bytes → 4 bytes)
 *  - EF AC 93-97: presentation-form ligatures 'ﬓ'-'ﬗ' (U+FB13-U+FB17) → 2 codepoints each
 *
 *  The EF AC pair alarms without a third-byte refinement, exactly like the Ice Lake
 *  reference: the only EF AC neighbors are the Latin/Hebrew presentation forms, which
 *  never appear inside Armenian haystacks, so the coarser test costs nothing in practice.
 */
/* `full_fold` is all ones under the full folding, and zero under the simple one */
SZ_HELPER_INLINE uint32_t sz_utf8_uncased_search_haswell_armenian_alarm_ymm_(__m256i text_ymm, uint32_t full_fold) {
    // Lead bytes (2 CMPEQ + movemask)
    uint32_t is_d6_mask = (uint32_t)_mm256_movemask_epi8(_mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0xD6)));
    uint32_t is_ef_mask = (uint32_t)_mm256_movemask_epi8(_mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0xEF)));

    // Second bytes (2 CMPEQ + movemask)
    uint32_t is_87_mask = (uint32_t)_mm256_movemask_epi8(_mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0x87)));
    uint32_t is_ac_mask = (uint32_t)_mm256_movemask_epi8(_mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0xAC)));

    // Danger mask construction
    // Ech-Yiwn under the full folding alone: under the simple one no other character is equal
    // to it, and no window has it
    return ((is_d6_mask << 1) & is_87_mask & full_fold) | // Ech-Yiwn (D6 87)
           ((is_ef_mask << 1) & is_ac_mask);  // Ligatures (EF AC xx)
}

/**
 *  @brief Fold a YMM register using Greek case-folding rules.
 *  @sa sz_utf8_uncased_rune_safe_greek_k
 *
 *  Monotonic Greek folds entirely on the byte after a CE/CF/C2 lead:
 *  - CE 91-9F: 'Α'-'Ο' → CE B1-BF 'α'-'ο' (second +0x20)
 *  - CE A0-A9: 'Π'-'Ω' → CF 80-89 'π'-'ω' (second −0x20, lead CE → CF)
 *  - CE 86: 'Ά' → CE AC 'ά' (second +0x26)
 *  - CE 88-8A: 'Έ'-'Ί' → CE AD-AF 'έ'-'ί' (second +0x25)
 *  - CE 8C: 'Ό' → CF 8C 'ό' (lead change only)
 *  - CE 8E-8F: 'Ύ','Ώ' → CF 8D-8E 'ύ','ώ' (second −1, lead CE → CF)
 *  - CE AA-AB: 'Ϊ','Ϋ' → CF 8A-8B 'ϊ','ϋ' (second −0x20, lead CE → CF)
 *  - CF 82: 'ς' → CF 83 'σ' (final sigma, +1)
 *  - C2 B5: 'µ' → CE BC 'μ' (micro sign joins Greek mu: lead +0x0C, second +0x07)
 *
 *  Every rule hits DISJOINT byte positions, so the per-rule deltas merge into one offset
 *  vector with AND/OR ops and a single add applies them all. All CE → CF lead rewrites are
 *  a +1 increment, propagated back from the second-byte flags through `next_bytes` like
 *  the Eszett rewrite in the Western European fold.
 */
SZ_HELPER_INLINE __m256i sz_utf8_uncased_search_haswell_greek_fold_ymm_(__m256i text_ymm) {
    __m256i result_ymm = sz_utf8_uncased_search_haswell_ascii_fold_ymm_(text_ymm);
    __m256i previous_bytes_ymm = sz_utf8_uncased_haswell_previous_bytes_(text_ymm);
    __m256i is_after_ce_ymm = _mm256_cmpeq_epi8(previous_bytes_ymm, _mm256_set1_epi8((char)0xCE));
    __m256i is_after_cf_ymm = _mm256_cmpeq_epi8(previous_bytes_ymm, _mm256_set1_epi8((char)0xCF));
    __m256i is_after_c2_ymm = _mm256_cmpeq_epi8(previous_bytes_ymm, _mm256_set1_epi8((char)0xC2));

    // Second-byte classes after a CE lead
    __m256i is_basic1_ymm = _mm256_and_si256(is_after_ce_ymm, //
                                             sz_utf8_uncased_haswell_in_byte_range_(text_ymm, 0x91, 0x0F));
    __m256i is_basic2_ymm = _mm256_and_si256(is_after_ce_ymm, //
                                             sz_utf8_uncased_haswell_in_byte_range_(text_ymm, 0xA0, 0x0A));
    __m256i is_86_ymm = _mm256_and_si256(is_after_ce_ymm, //
                                         _mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0x86)));
    __m256i is_88_8a_ymm = _mm256_and_si256(is_after_ce_ymm, //
                                            sz_utf8_uncased_haswell_in_byte_range_(text_ymm, 0x88, 0x03));
    __m256i is_8c_ymm = _mm256_and_si256(is_after_ce_ymm, //
                                         _mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0x8C)));
    __m256i is_8e_8f_ymm = _mm256_and_si256(is_after_ce_ymm, //
                                            sz_utf8_uncased_haswell_in_byte_range_(text_ymm, 0x8E, 0x02));
    __m256i is_dialytika_ymm = _mm256_and_si256(is_after_ce_ymm, //
                                                sz_utf8_uncased_haswell_in_byte_range_(text_ymm, 0xAA, 0x02));

    // Final sigma 'ς' (CF 82) and the micro sign's second byte (C2 B5)
    __m256i is_final_sigma_ymm = _mm256_and_si256(is_after_cf_ymm, //
                                                  _mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0x82)));
    __m256i is_micro_second_ymm = _mm256_and_si256(is_after_c2_ymm, //
                                                   _mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0xB5)));

    // Propagate the lead rewrites back from the second-byte flags: CE → CF is +1 for four
    // classes; the micro sign's C2 → CE is +0x0C and stays separate
    __m256i promote_lead_ymm = sz_utf8_uncased_haswell_next_bytes_(
        _mm256_or_si256(_mm256_or_si256(is_basic2_ymm, is_dialytika_ymm), _mm256_or_si256(is_8c_ymm, is_8e_8f_ymm)));
    __m256i micro_lead_ymm = sz_utf8_uncased_haswell_next_bytes_(is_micro_second_ymm);

    // Disjoint positions merge into ONE offset vector and a single add
    __m256i is_minus_20_ymm = _mm256_or_si256(is_basic2_ymm, is_dialytika_ymm);
    __m256i is_plus_one_ymm = _mm256_or_si256(is_final_sigma_ymm, promote_lead_ymm);
    __m256i offsets_ymm = _mm256_and_si256(is_basic1_ymm, _mm256_set1_epi8(0x20));
    offsets_ymm = _mm256_or_si256(offsets_ymm, _mm256_and_si256(is_minus_20_ymm, _mm256_set1_epi8((char)0xE0)));
    offsets_ymm = _mm256_or_si256(offsets_ymm, _mm256_and_si256(is_86_ymm, _mm256_set1_epi8(0x26)));
    offsets_ymm = _mm256_or_si256(offsets_ymm, _mm256_and_si256(is_88_8a_ymm, _mm256_set1_epi8(0x25)));
    offsets_ymm = _mm256_or_si256(offsets_ymm, _mm256_and_si256(is_8e_8f_ymm, _mm256_set1_epi8((char)0xFF)));
    offsets_ymm = _mm256_or_si256(offsets_ymm, _mm256_and_si256(is_plus_one_ymm, _mm256_set1_epi8(0x01)));
    offsets_ymm = _mm256_or_si256(offsets_ymm, _mm256_and_si256(is_micro_second_ymm, _mm256_set1_epi8(0x07)));
    offsets_ymm = _mm256_or_si256(offsets_ymm, _mm256_and_si256(micro_lead_ymm, _mm256_set1_epi8(0x0C)));
    return _mm256_add_epi8(result_ymm, offsets_ymm);
}

/**
 *  @brief Alarm function for Greek danger zone detection.
 *
 *  Detects positions where danger characters occur that require special handling:
 *  - CE 90 / CE B0: 'ΐ', 'ΰ' expand to 3 codepoints when folded
 *  - CF 90, 91, 95, 96: Greek symbols 'ϐ', 'ϑ', 'ϕ', 'ϖ' fold to basic letters
 *  - CF B0, B1, B4, B5: 'ϰ', 'ϱ', 'ϴ', 'ϵ' fold to basic letters ('ϴ' → CE B8 'θ')
 *  - E2 84: Ohm sign 'Ω' (U+2126) prefix (3 bytes → 2 bytes)
 *  - E1 (blanket): polytonic Greek Extended, with single-, double-, and triple-expanding folds
 *  - CD (blanket): archaic letters and combining marks adjacent to the Greek block
 *
 *  Modern Greek text is pure CE/CF sequences, so the blanket E1/CD lead alarms almost
 *  never fire - but when they do, the driver's step−2 retreat keeps a 3-byte danger
 *  sequence straddling the chunk edge fully visible in the next chunk.
 */
SZ_HELPER_INLINE uint32_t sz_utf8_uncased_search_haswell_greek_alarm_ymm_(__m256i text_ymm, uint32_t load_mask) {
    (void)load_mask; // Present for the shared `index_fold_alarm_t` signature

    // Lead bytes (5 CMPEQ + movemask)
    uint32_t is_ce_mask = (uint32_t)_mm256_movemask_epi8(_mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0xCE)));
    uint32_t is_cf_mask = (uint32_t)_mm256_movemask_epi8(_mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0xCF)));
    uint32_t is_e2_mask = (uint32_t)_mm256_movemask_epi8(_mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0xE2)));
    uint32_t is_e1_mask = (uint32_t)_mm256_movemask_epi8(_mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0xE1)));
    uint32_t is_cd_mask = (uint32_t)_mm256_movemask_epi8(_mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0xCD)));

    // Second bytes (9 CMPEQ + movemask)
    uint32_t is_90_mask = (uint32_t)_mm256_movemask_epi8(_mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0x90)));
    uint32_t is_b0_mask = (uint32_t)_mm256_movemask_epi8(_mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0xB0)));
    uint32_t is_9x_mask = is_90_mask |
                          (uint32_t)_mm256_movemask_epi8(_mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0x91))) |
                          (uint32_t)_mm256_movemask_epi8(_mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0x95))) |
                          (uint32_t)_mm256_movemask_epi8(_mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0x96)));
    uint32_t is_bx_mask = is_b0_mask |
                          (uint32_t)_mm256_movemask_epi8(_mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0xB1))) |
                          (uint32_t)_mm256_movemask_epi8(_mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0xB4))) |
                          (uint32_t)_mm256_movemask_epi8(_mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0xB5)));
    uint32_t is_84_mask = (uint32_t)_mm256_movemask_epi8(_mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0x84)));

    // Danger mask construction
    return ((is_ce_mask << 1) & (is_90_mask | is_b0_mask)) | // 'ΐ', 'ΰ' (CE 90 / CE B0)
           ((is_cf_mask << 1) & (is_9x_mask | is_bx_mask)) | // Greek symbols (CF 9x / CF Bx)
           ((is_e2_mask << 1) & is_84_mask) |                // Ohm sign (E2 84 A6)
           is_e1_mask | is_cd_mask;                          // Blanket polytonic & archaic leads
}

/**
 *  @brief Fold a YMM register using Vietnamese case-folding rules.
 *  @sa sz_utf8_uncased_rune_safe_vietnamese_k
 *
 *  Vietnamese letters spread across four Latin blocks, all folding in place:
 *  - C3 80-9E: Latin-1 Supplement uppercase → +0x20, except the caseless '×' (C3 97)
 *  - C4/C5: Latin Extended-A folds with +1 keyed on continuation parity - the codepoint's
 *    low bit equals the byte's low bit. Most of the block folds EVEN seconds; the
 *    sub-ranges C4 B9-BE ('Ĺ'-'ľ') and C5 80-88 ('ŀ'-'ň') invert and fold ODD seconds
 *  - C6 A0 / C6 AF: 'Ơ' → 'ơ' and 'Ư' → 'ư' (+1)
 *  - E1 B8-BB: Latin Extended Additional folds EVEN third bytes with +1, except the
 *    expanding E1 BA 96-9F block ('ẖ'-'ẟ'), which the alarm routes to the serial scanner
 *
 *  The third-byte rule needs the byte TWO lanes back, so a second `previous_bytes` pass
 *  materializes it; all rule masks flag disjoint positions and merge into one offset add.
 */
SZ_HELPER_INLINE __m256i sz_utf8_uncased_search_haswell_vietnamese_fold_ymm_(__m256i text_ymm) {
    __m256i result_ymm = sz_utf8_uncased_search_haswell_ascii_fold_ymm_(text_ymm);
    __m256i previous_bytes_ymm = sz_utf8_uncased_haswell_previous_bytes_(text_ymm);
    __m256i previous2_bytes_ymm = sz_utf8_uncased_haswell_previous_bytes_(previous_bytes_ymm);
    __m256i is_after_c3_ymm = _mm256_cmpeq_epi8(previous_bytes_ymm, _mm256_set1_epi8((char)0xC3));
    __m256i is_after_c4_ymm = _mm256_cmpeq_epi8(previous_bytes_ymm, _mm256_set1_epi8((char)0xC4));
    __m256i is_after_c5_ymm = _mm256_cmpeq_epi8(previous_bytes_ymm, _mm256_set1_epi8((char)0xC5));
    __m256i is_after_c6_ymm = _mm256_cmpeq_epi8(previous_bytes_ymm, _mm256_set1_epi8((char)0xC6));

    // 1. Latin-1 Supplement: C3 80-9E → +0x20, except '×' (C3 97)
    __m256i is_c3_target_ymm = _mm256_and_si256(
        is_after_c3_ymm, _mm256_andnot_si256(_mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0x97)),
                                             sz_utf8_uncased_haswell_in_byte_range_(text_ymm, 0x80, 0x1F)));

    // 2. Latin Extended-A: +1 on EVEN seconds, except the inverted sub-ranges C4 B9-BE and
    //    C5 00-88 (the unsigned `≤ 88` bound mirrors the Ice Lake reference) which fold ODD
    __m256i is_odd_ymm = _mm256_cmpeq_epi8(_mm256_and_si256(text_ymm, _mm256_set1_epi8(0x01)), _mm256_set1_epi8(0x01));
    __m256i is_inverted_ymm = _mm256_or_si256(
        _mm256_and_si256(is_after_c4_ymm, sz_utf8_uncased_haswell_in_byte_range_(text_ymm, 0xB9, 0x06)),
        _mm256_and_si256(is_after_c5_ymm, sz_utf8_uncased_haswell_in_byte_range_(text_ymm, 0x00, 0x89)));
    __m256i is_extended_even_ymm = _mm256_andnot_si256(
        is_odd_ymm, _mm256_andnot_si256(is_inverted_ymm, _mm256_or_si256(is_after_c4_ymm, is_after_c5_ymm)));
    __m256i fold_extended_ymm = _mm256_or_si256(is_extended_even_ymm, _mm256_and_si256(is_inverted_ymm, is_odd_ymm));

    // 3. Latin Extended-B: 'Ơ' (C6 A0) and 'Ư' (C6 AF) → +1
    __m256i is_c6_target_ymm = _mm256_and_si256(
        is_after_c6_ymm, _mm256_or_si256(_mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0xA0)),
                                         _mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0xAF))));

    // 4. Latin Extended Additional: EVEN third bytes after an E1 B8-BB pair → +1,
    //    except the expanding E1 BA 96-9F block
    __m256i is_after_e1_pair_ymm = _mm256_and_si256(
        _mm256_cmpeq_epi8(previous2_bytes_ymm, _mm256_set1_epi8((char)0xE1)),
        sz_utf8_uncased_haswell_in_byte_range_(previous_bytes_ymm, 0xB8, 0x04));
    __m256i is_excluded_third_ymm = _mm256_and_si256(
        _mm256_cmpeq_epi8(previous_bytes_ymm, _mm256_set1_epi8((char)0xBA)),
        sz_utf8_uncased_haswell_in_byte_range_(text_ymm, 0x96, 0x0A));
    __m256i fold_e1_ymm = _mm256_andnot_si256(is_odd_ymm,
                                              _mm256_andnot_si256(is_excluded_third_ymm, is_after_e1_pair_ymm));

    // The rules that go by parity are for continuation bytes: behind a letter that is cut off
    // they would change the lead byte or the ASCII character that comes next.
    __m256i is_continuation_ymm = sz_utf8_uncased_haswell_in_byte_range_(text_ymm, 0x80, 0x40);
    __m256i fold_parity_ymm = _mm256_and_si256(is_continuation_ymm, _mm256_or_si256(fold_extended_ymm, fold_e1_ymm));

    // Disjoint positions merge into ONE offset vector and a single add
    __m256i is_plus_one_ymm = _mm256_or_si256(fold_parity_ymm, is_c6_target_ymm);
    __m256i offsets_ymm = _mm256_or_si256(_mm256_and_si256(is_c3_target_ymm, _mm256_set1_epi8(0x20)),
                                          _mm256_and_si256(is_plus_one_ymm, _mm256_set1_epi8(0x01)));
    return _mm256_add_epi8(result_ymm, offsets_ymm);
}

/**
 *  @brief Alarm function for Vietnamese danger zone detection.
 *
 *  Detects positions where danger characters occur that require special handling:
 *  - E1 BA 96-9F: 'ẖ'-'ẟ' expand to ASCII-led sequences when folded ('ẞ' → "ss"); the
 *    third-byte qualification matters because the rest of E1 BA covers Vietnamese letters
 *    that fold in place - flagging them blanket-style would send dense Vietnamese text
 *    into the serial danger-zone scanner on every chunk
 *  - C3 9F: 'ß' (U+00DF) → "ss" (1 rune → 2 runes)
 *  - C5 BF: 'ſ' (U+017F) → 's' (2 bytes → 1 byte)
 *  - EF AC 80-86: Latin ligatures 'ﬀ'-'ﬆ' → ASCII pairs/triples
 *  - E2 84 AA: 'K' Kelvin sign (3 bytes → 1 byte)
 *  - C4 BF: 'Ŀ' (U+013F) → 'ŀ' (C5 80), and C5 B8: 'Ÿ' (U+0178) → 'ÿ' (C3 BF): the fold
 *    is in place, and these two change their lead byte
 *
 *  Ice Lake qualifies the third-byte range compare with the load mask; here the driver's
 *  padded loads already zero every absent byte, and zero never lands inside [96, 9F], so
 *  the unqualified compare is exactly as safe-negative on tail chunks. Unlike the other
 *  alarms, the result is shifted back to the SEQUENCE-START positions, mirroring the
 *  Ice Lake reference bit-for-bit.
 */
/* `full_fold` is all ones under the full folding, and zero under the simple one */
SZ_HELPER_INLINE uint32_t sz_utf8_uncased_search_haswell_vietnamese_alarm_ymm_(__m256i text_ymm, uint32_t full_fold) {
    // Lead bytes (6 CMPEQ + movemask)
    uint32_t is_e1_mask = (uint32_t)_mm256_movemask_epi8(_mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0xE1)));
    uint32_t is_c3_mask = (uint32_t)_mm256_movemask_epi8(_mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0xC3)));
    uint32_t is_c4_mask = (uint32_t)_mm256_movemask_epi8(_mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0xC4)));
    uint32_t is_c5_mask = (uint32_t)_mm256_movemask_epi8(_mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0xC5)));
    uint32_t is_ef_mask = (uint32_t)_mm256_movemask_epi8(_mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0xEF)));
    uint32_t is_e2_mask = (uint32_t)_mm256_movemask_epi8(_mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0xE2)));

    // Vietnamese text is dense in E1 (and the safe E1 BA letters), but plain Latin chunks
    // skip all the second-byte work behind this early exit
    if (!(is_e1_mask | is_c3_mask | is_c4_mask | is_c5_mask | is_ef_mask | is_e2_mask)) return 0;

    // E1 BA pairs refine on the expanding 96-9F third byte
    uint32_t is_ba_second_mask = (is_e1_mask << 1) & (uint32_t)_mm256_movemask_epi8(
                                                         _mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0xBA)));
    uint32_t is_bad_third_mask = (is_ba_second_mask << 1) &
                                 (uint32_t)_mm256_movemask_epi8(
                                     sz_utf8_uncased_haswell_in_byte_range_(text_ymm, 0x96, 0x0A));

    // Two-byte pair alarms (5 CMPEQ + movemask)
    uint32_t is_bf_mask = (uint32_t)_mm256_movemask_epi8(_mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0xBF)));
    // Sharp S under the full folding alone: under the simple one no other character but its
    // capital is equal to it, and no window has either
    uint32_t sharp_s_mask = (is_c3_mask << 1) & full_fold &
                            (uint32_t)_mm256_movemask_epi8(_mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0x9F)));
    uint32_t long_s_mask = (is_c5_mask << 1) & is_bf_mask;
    uint32_t ligature_mask = (is_ef_mask << 1) &
                             (uint32_t)_mm256_movemask_epi8(_mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0xAC)));
    uint32_t kelvin_mask = (is_e2_mask << 1) &
                           (uint32_t)_mm256_movemask_epi8(_mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0x84)));
    // L with middle dot (C4 BF) and Y with diaeresis (C5 B8) change their lead byte when folded
    uint32_t l_dot_mask = (is_c4_mask << 1) & is_bf_mask;
    uint32_t y_diaeresis_mask = (is_c5_mask << 1) &
                                (uint32_t)_mm256_movemask_epi8(_mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0xB8)));

    // Shift back to sequence-start positions
    return (is_bad_third_mask >> 2) |
           ((sharp_s_mask | long_s_mask | ligature_mask | kelvin_mask | l_dot_mask | y_diaeresis_mask) >> 1);
}

/**
 *  @brief Alarm function for Georgian danger zone detection.
 *
 *  Georgian Mkhedruli (E1 83 xx and the tail of E1 82) is caseless, so the haystack-side
 *  hazards are the OTHER Georgian scripts, which all fold across blocks:
 *  - E1 B2 xx: Mtavruli uppercase, folds to Mkhedruli
 *  - E1 82 A0-E5: Asomtavruli historical uppercase, folds to Nuskhuri
 *  - E2 B4 xx: Nuskhuri, target of Asomtavruli folds
 *
 *  Modern Georgian is E1 83 leads, so neither second-byte pair matches and the kernel
 *  almost never alarms. The Asomtavruli third-byte range compare is unqualified by the
 *  load mask: the driver's padded loads zero absent bytes, and zero never lands inside
 *  [A0, E5], so tail chunks stay safe-negative. The result is shifted back to the
 *  SEQUENCE-START positions, mirroring the Ice Lake reference bit-for-bit.
 */
SZ_HELPER_INLINE uint32_t sz_utf8_uncased_search_haswell_georgian_alarm_ymm_(__m256i text_ymm, uint32_t load_mask) {
    (void)load_mask; // Padded loads zero absent bytes, so range compares are safe-negative

    // Lead bytes (2 CMPEQ + movemask)
    uint32_t is_e1_mask = (uint32_t)_mm256_movemask_epi8(_mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0xE1)));
    uint32_t is_e2_mask = (uint32_t)_mm256_movemask_epi8(_mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0xE2)));

    // Second bytes (3 CMPEQ + movemask)
    uint32_t is_b2_mask = (uint32_t)_mm256_movemask_epi8(_mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0xB2)));
    uint32_t is_82_mask = (uint32_t)_mm256_movemask_epi8(_mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0x82)));
    uint32_t is_b4_mask = (uint32_t)_mm256_movemask_epi8(_mm256_cmpeq_epi8(text_ymm, _mm256_set1_epi8((char)0xB4)));

    // E1 B2 = Mtavruli; E1 82 refines on the A0-E5 third byte for Asomtavruli; E2 B4 = Nuskhuri
    uint32_t mtavruli_mask = (is_e1_mask << 1) & is_b2_mask;
    uint32_t asomtavruli_mask = (((is_e1_mask << 1) & is_82_mask) << 1) &
                                (uint32_t)_mm256_movemask_epi8(
                                    sz_utf8_uncased_haswell_in_byte_range_(text_ymm, 0xA0, 0x46));
    uint32_t nuskhuri_mask = (is_e2_mask << 1) & is_b4_mask;

    // Shift back to sequence-start positions
    return (mtavruli_mask >> 1) | (asomtavruli_mask >> 2) | (nuskhuri_mask >> 1);
}

/*
 * The alarm of the ASCII kernel that has one. It is not of StringZilla, which
 * has no such kernel: a window of ASCII characters there is one that no
 * character below can have a part in, which many a short needle has none of.
 *
 * It goes off for the characters that fold to an ASCII character, or to more
 * than one with an ASCII one among them. With none of them in a chunk, what
 * folds to the ASCII window is ASCII, and the fold of the kernel has it. Each
 * has a bit, for its bytes to be looked up by their halves:
 *
 *   01  C3 9F        'ß' → "ss"
 *   02  C4 B0        'İ' → 'i' and a dot above, and C7 B0, 'ǰ' → 'j' and a caron
 *   04  C5 89        'ŉ' → an apostrophe and 'n'
 *   08  E1 BA 96-9E  'ẖ' 'ẗ' 'ẘ' 'ẙ' 'ẚ' → the letter and a mark, and 'ẞ' → "ss"
 *   10  E2 84 AA     the Kelvin sign → 'k'
 *   20  EF AC 80-86  'ﬀ' to 'ﬆ' → "ff" to "st"
 *   40  C5 BF        'ſ' → 's'
 *
 * A byte has the bits of the characters it can be the first byte of, the
 * second one, and the third one: the bits its high half has and its low half
 * has too. The third byte of a character of two bytes is any byte. A
 * character is where a byte, the one in front of it and the one behind it
 * have a bit in common.
 *
 * `alarms` has the bits that count: the ones of the characters that fold to
 * a character of the window, under the folding of the search. Go has them
 * (asciiAlarms).
 */

/* The bits the two halves of each byte have in common. A table is for the high half, then the low one. */
SZ_HELPER_INLINE __m256i index_fold_ascii_alarm_bits_(__m256i bytes, __m128i high, __m128i low) {
    const __m256i half = _mm256_set1_epi8(0x0F);
    return _mm256_and_si256(
        _mm256_shuffle_epi8(_mm256_broadcastsi128_si256(high), _mm256_and_si256(_mm256_srli_epi16(bytes, 4), half)),
        _mm256_shuffle_epi8(_mm256_broadcastsi128_si256(low), _mm256_and_si256(bytes, half)));
}

SZ_HELPER_INLINE uint32_t index_fold_ascii_alarm_avx2_(__m256i text, uint32_t alarms) {
    /* None of the characters is ASCII, and most chunks of a text in the Latin alphabet are */
    if (!_mm256_movemask_epi8(text))
        return 0;

    /*
     * Nor has a text in most other alphabets the first byte of one that counts:
     * C, E, then E1, E2, C3, C4, C5, C7, EF
     */
    const __m256i first = _mm256_and_si256(
        index_fold_ascii_alarm_bits_(
            text, _mm_setr_epi8(0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0x47, 0, 0x38, 0),
            _mm_setr_epi8(0, 0x08, 0x10, 0x01, 0x02, 0x44, 0, 0x02, 0, 0, 0, 0, 0, 0, 0, 0x20)),
        _mm256_set1_epi8((char)alarms));
    if (_mm256_testz_si256(first, first))
        return 0;

    /*
     * The bits a byte has in common with the one in front of it and the one behind it.
     * The second byte: 84 89, 9F, AC, B0 BA BF, then B0, 84, 89, BA, AC, 9F BF
     */
    __m256i bits = _mm256_and_si256(
        sz_utf8_uncased_haswell_previous_bytes_(first),
        index_fold_ascii_alarm_bits_(
            text, _mm_setr_epi8(0, 0, 0, 0, 0, 0, 0, 0, 0x14, 0x01, 0x20, 0x4A, 0, 0, 0, 0),
            _mm_setr_epi8(0x02, 0, 0, 0, 0x10, 0, 0, 0, 0, 0x04, 0x08, 0, 0x20, 0, 0, 0x41)));
    /* The third byte: 80-86, 96-9E, AA, then 0 to 6 of 80-86, 6 to E of 96-9E, A of AA */
    bits = _mm256_and_si256(
        bits, index_fold_ascii_alarm_bits_(
                  sz_utf8_uncased_haswell_next_bytes_(text),
                  _mm_setr_epi8(0x47, 0x47, 0x47, 0x47, 0x47, 0x47, 0x47, 0x47, 0x67, 0x4F, 0x57, 0x47, 0x47, 0x47, 0x47,
                                0x47),
                  _mm_setr_epi8(0x67, 0x67, 0x67, 0x67, 0x67, 0x67, 0x6F, 0x4F, 0x4F, 0x4F, 0x5F, 0x4F, 0x4F, 0x4F, 0x4F,
                                0x47)));
    return !_mm256_testz_si256(bits, bits);
}

/* The scan loop, and the kernels made of it. */

typedef __m256i (*index_fold_fold_t)(__m256i text);
typedef uint32_t (*index_fold_alarm_t)(__m256i text, uint32_t full_fold);

/*
 * Looks at the haystack in chunks of 32 bytes, for as long as there is a whole
 * chunk. A chunk answers for the first `step` positions in it: a window that
 * starts at one of them ends in the chunk, and with an alarm a character that
 * starts in such a window is in the chunk with all of its bytes, so the alarm
 * sees it. The next chunk starts `step` bytes on.
 *
 * `fold` and `alarm` are constants where this is called, and all of it becomes
 * one function without a call.
 */
SZ_HELPER_INLINE int64_t index_fold_scan_avx2_(index_fold_fold_t fold, index_fold_alarm_t alarm,
                                               const unsigned char *haystack, int64_t haystack_len,
                                               const void *needle_window)
{
    const index_fold_window_t *needle = (const index_fold_window_t *)needle_window;
    const int64_t window_length = needle->folded_length;
    const int64_t step = 33 - window_length - (alarm ? 2 : 0);
    const uint32_t step_mask = sz_utf8_uncased_haswell_mask_until_((size_t)step);
    const uint32_t alarms = needle->alarms;

    const uint32_t offset_second = needle->probe_second;
    const uint32_t offset_third = needle->probe_third;
    const uint32_t offset_last = (uint32_t)(window_length - 1);

    /* The four bytes of the window a position has to have to be a candidate */
    const __m256i probe_first = _mm256_set1_epi8((char)needle->folded[0]);
    const __m256i probe_second = _mm256_set1_epi8((char)needle->folded[offset_second]);
    const __m256i probe_third = _mm256_set1_epi8((char)needle->folded[offset_third]);
    const __m256i probe_last = _mm256_set1_epi8((char)needle->folded[offset_last]);

    const __m128i lanes = _mm_setr_epi8(0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15);
    const __m128i window = _mm_loadu_si128((const __m128i *)needle->folded);
    const __m128i window_keep = _mm_cmpgt_epi8(_mm_set1_epi8((char)window_length), lanes);
    const uint32_t window_mask = sz_utf8_uncased_haswell_mask_until_((size_t)window_length);

    int64_t position = 0;
    for (; position + 32 <= haystack_len; position += step) {
        const __m256i text = _mm256_loadu_si256((const __m256i *)(haystack + position));

        if (alarm && alarm(text, alarms))
            return (position << 2) | INDEX_FOLD_SCAN_DANGER;

        const __m256i folded = fold(text);

        uint32_t candidates = (uint32_t)_mm256_movemask_epi8(_mm256_cmpeq_epi8(folded, probe_first));
        candidates &= (uint32_t)_mm256_movemask_epi8(_mm256_cmpeq_epi8(folded, probe_second)) >> offset_second;
        candidates &= (uint32_t)_mm256_movemask_epi8(_mm256_cmpeq_epi8(folded, probe_third)) >> offset_third;
        candidates &= (uint32_t)_mm256_movemask_epi8(_mm256_cmpeq_epi8(folded, probe_last)) >> offset_last;
        candidates &= step_mask;

        for (; candidates; candidates &= candidates - 1) {
            const int64_t offset = __builtin_ctz(candidates);

            /*
             * The bytes of the window, folded by themselves: with nothing in
             * front of them and nothing behind them, so that a character the
             * window ends in the middle of does not fold as a whole one.
             *
             * For offset <= 16, all 16 bytes starting at haystack+position+offset
             * lie inside the 32-byte chunk. For offset > 16, offset + window_length <= 32
             * means the entire window lies in the high 128-bit lane of `text`,
             * extracted with a single pshufb without reading past the chunk.
             */
            __m128i raw;
            if (offset <= 16) {
                raw = _mm_loadu_si128((const __m128i *)(haystack + position + offset));
            } else {
                const __m128i hi = _mm256_extracti128_si256(text, 1);
                raw = _mm_shuffle_epi8(hi, _mm_add_epi8(lanes, _mm_set1_epi8((char)(offset - 16))));
            }
            raw = _mm_and_si128(raw, window_keep);

            const __m256i folded_window = fold(_mm256_inserti128_si256(_mm256_setzero_si256(), raw, 0));
            const uint32_t equal_mask = (uint32_t)_mm_movemask_epi8(
                _mm_cmpeq_epi8(_mm256_castsi256_si128(folded_window), window));
            if ((equal_mask & window_mask) == window_mask)
                return ((position + offset) << 2) | INDEX_FOLD_SCAN_CANDIDATE;
        }
    }

    return (position << 2) | INDEX_FOLD_SCAN_END;
}

// gocc: scanASCIIAVX2(haystack string, needle *needleWindow) int
int64_t index_fold_scan_ascii_avx2(const unsigned char *haystack, int64_t haystack_len,
                                   const void *needle)
{
    return index_fold_scan_avx2_(sz_utf8_uncased_search_haswell_ascii_fold_ymm_, (index_fold_alarm_t)0,
                                 haystack, haystack_len, needle);
}

/* For a window of ASCII characters that a character with more bytes can fold to a part of */
// gocc: scanASCIIAlarmAVX2(haystack string, needle *needleWindow) int
int64_t index_fold_scan_ascii_alarm_avx2(const unsigned char *haystack, int64_t haystack_len,
                                         const void *needle)
{
    return index_fold_scan_avx2_(sz_utf8_uncased_search_haswell_ascii_fold_ymm_, index_fold_ascii_alarm_avx2_,
                                 haystack, haystack_len, needle);
}

// gocc: scanWesternEuropeAVX2(haystack string, needle *needleWindow) int
int64_t index_fold_scan_western_europe_avx2(const unsigned char *haystack, int64_t haystack_len,
                                            const void *needle)
{
    return index_fold_scan_avx2_(sz_utf8_uncased_search_haswell_western_europe_fold_ymm_,
                                 sz_utf8_uncased_search_haswell_western_europe_alarm_ymm_,
                                 haystack, haystack_len, needle);
}

// gocc: scanCentralEuropeAVX2(haystack string, needle *needleWindow) int
int64_t index_fold_scan_central_europe_avx2(const unsigned char *haystack, int64_t haystack_len,
                                            const void *needle)
{
    return index_fold_scan_avx2_(sz_utf8_uncased_search_haswell_central_europe_fold_ymm_,
                                 sz_utf8_uncased_search_haswell_central_europe_alarm_ymm_,
                                 haystack, haystack_len, needle);
}

// gocc: scanCyrillicAVX2(haystack string, needle *needleWindow) int
int64_t index_fold_scan_cyrillic_avx2(const unsigned char *haystack, int64_t haystack_len,
                                      const void *needle)
{
    return index_fold_scan_avx2_(sz_utf8_uncased_search_haswell_cyrillic_fold_ymm_,
                                 sz_utf8_uncased_search_haswell_cyrillic_alarm_ymm_,
                                 haystack, haystack_len, needle);
}

// gocc: scanGreekAVX2(haystack string, needle *needleWindow) int
int64_t index_fold_scan_greek_avx2(const unsigned char *haystack, int64_t haystack_len,
                                   const void *needle)
{
    return index_fold_scan_avx2_(sz_utf8_uncased_search_haswell_greek_fold_ymm_,
                                 sz_utf8_uncased_search_haswell_greek_alarm_ymm_,
                                 haystack, haystack_len, needle);
}

// gocc: scanArmenianAVX2(haystack string, needle *needleWindow) int
int64_t index_fold_scan_armenian_avx2(const unsigned char *haystack, int64_t haystack_len,
                                      const void *needle)
{
    return index_fold_scan_avx2_(sz_utf8_uncased_search_haswell_armenian_fold_ymm_,
                                 sz_utf8_uncased_search_haswell_armenian_alarm_ymm_,
                                 haystack, haystack_len, needle);
}

// gocc: scanVietnameseAVX2(haystack string, needle *needleWindow) int
int64_t index_fold_scan_vietnamese_avx2(const unsigned char *haystack, int64_t haystack_len,
                                        const void *needle)
{
    return index_fold_scan_avx2_(sz_utf8_uncased_search_haswell_vietnamese_fold_ymm_,
                                 sz_utf8_uncased_search_haswell_vietnamese_alarm_ymm_,
                                 haystack, haystack_len, needle);
}

/* Georgian has no case to fold in its own letters, it is the ASCII around them that is folded */
// gocc: scanGeorgianAVX2(haystack string, needle *needleWindow) int
int64_t index_fold_scan_georgian_avx2(const unsigned char *haystack, int64_t haystack_len,
                                      const void *needle)
{
    return index_fold_scan_avx2_(sz_utf8_uncased_search_haswell_ascii_fold_ymm_,
                                 sz_utf8_uncased_search_haswell_georgian_alarm_ymm_,
                                 haystack, haystack_len, needle);
}

/* The kernel for a needle without a case. */

/* needleProbes of scan.go */
typedef struct {
    uint8_t offsets[3];
    uint8_t bytes[3];
    uint8_t reach;
} index_fold_probes_t;

_Static_assert(sizeof(index_fold_probes_t) == 7, "the probes are not as scan.go has them");

/*
 * Looks for three bytes of the needle, each at its place in it: a position
 * the haystack has all three from is a candidate. Nothing is folded and there
 * is no alarm, as a needle without a case is in the haystack byte for byte.
 *
 * Each of the three is loaded from the haystack at its place, as sz_find of
 * StringZilla does, so a step has 64 positions whatever the needle is. The
 * last step is at the last 64 positions that have the three bytes in the
 * haystack, over the ones of the step before it if it has to be: with it all
 * of the haystack is looked at, and the end is where the needle does not fit
 * any more. A haystack too short for one step is not looked at.
 */
// gocc: scanCaselessAVX2(haystack string, probes *needleProbes) int
int64_t index_fold_scan_caseless_avx2(const unsigned char *haystack, int64_t haystack_len,
                                      const void *needle_probes)
{
    const index_fold_probes_t *probes = (const index_fold_probes_t *)needle_probes;
    const int64_t reach = probes->reach;

    const unsigned char *first_at = haystack + probes->offsets[0];
    const unsigned char *second_at = haystack + probes->offsets[1];
    const unsigned char *third_at = haystack + probes->offsets[2];

    const __m256i first = _mm256_set1_epi8((char)probes->bytes[0]);
    const __m256i second = _mm256_set1_epi8((char)probes->bytes[1]);
    const __m256i third = _mm256_set1_epi8((char)probes->bytes[2]);

    /* Where the last step is */
    const int64_t last = haystack_len - reach - 64;
    if (last < 0)
        return INDEX_FOLD_SCAN_END;

    for (int64_t position = 0;; position = position + 64 < last ? position + 64 : last) {
        __m256i found[2];
        for (size_t register_index = 0; register_index != 2; ++register_index) {
            const int64_t at = position + 32 * (int64_t)register_index;
            found[register_index] = _mm256_and_si256(
                _mm256_and_si256(
                    _mm256_cmpeq_epi8(_mm256_loadu_si256((const __m256i *)(first_at + at)), first),
                    _mm256_cmpeq_epi8(_mm256_loadu_si256((const __m256i *)(second_at + at)), second)),
                _mm256_cmpeq_epi8(_mm256_loadu_si256((const __m256i *)(third_at + at)), third));
        }

        const __m256i any = _mm256_or_si256(found[0], found[1]);
        if (_mm256_testz_si256(any, any)) {
            if (position == last)
                break;
            continue;
        }

        const uint64_t candidates = (uint64_t)(uint32_t)_mm256_movemask_epi8(found[0]) |
                                    (uint64_t)(uint32_t)_mm256_movemask_epi8(found[1]) << 32;
        return ((position + __builtin_ctzll(candidates)) << 2) | INDEX_FOLD_SCAN_CANDIDATE;
    }

    return ((haystack_len - reach) << 2) | INDEX_FOLD_SCAN_END;
}

/* The kernel for the bits of three bytes that a fold leaves alone. */

/* maskedProbes of scan.go */
typedef struct {
    uint8_t offsets[3];
    uint8_t bytes[3];
    uint8_t masks[3];
    uint8_t reach;
} index_fold_masked_probes_t;

_Static_assert(sizeof(index_fold_masked_probes_t) == 10, "the masked probes are not as scan.go has them");

/*
 * The kernel for a needle without a case, with a mask for each of the bytes:
 * a position is a candidate if the haystack has the three there in the bits
 * of their masks. Nothing is folded, the bits that differ between the cases
 * of a character are the ones left out. There is no alarm: the bytes are of
 * characters that all the characters equal to them have the bytes of, but
 * for the bits left out. The steps and the end are the ones of the kernel
 * for a needle without a case, but for a haystack with fewer positions than a
 * step: they are looked at sixteen at a time in the same way, the last
 * sixteen over the ones before them. A haystack with fewer than sixteen is
 * not looked at.
 */
// gocc: scanProbesAVX2(haystack string, probes *maskedProbes) int
int64_t index_fold_scan_probes_avx2(const unsigned char *haystack, int64_t haystack_len,
                                    const void *masked_probes)
{
    const index_fold_masked_probes_t *probes = (const index_fold_masked_probes_t *)masked_probes;

    const unsigned char *first_at = haystack + probes->offsets[0];
    const unsigned char *second_at = haystack + probes->offsets[1];
    const unsigned char *third_at = haystack + probes->offsets[2];

    /* The positions that have the three bytes in the haystack */
    const int64_t places = haystack_len - probes->reach;

    /* Each of the two loops has the bytes and the masks in its own width */
    if (places >= 64) {
        const __m256i first = _mm256_set1_epi8((char)probes->bytes[0]);
        const __m256i second = _mm256_set1_epi8((char)probes->bytes[1]);
        const __m256i third = _mm256_set1_epi8((char)probes->bytes[2]);

        const __m256i first_mask = _mm256_set1_epi8((char)probes->masks[0]);
        const __m256i second_mask = _mm256_set1_epi8((char)probes->masks[1]);
        const __m256i third_mask = _mm256_set1_epi8((char)probes->masks[2]);

        /* Where the last step is */
        const int64_t last = places - 64;

        for (int64_t position = 0;; position = position + 64 < last ? position + 64 : last) {
            __m256i found[2];
            for (size_t register_index = 0; register_index != 2; ++register_index) {
                const int64_t at = position + 32 * (int64_t)register_index;
                found[register_index] = _mm256_and_si256(
                    _mm256_and_si256(
                        _mm256_cmpeq_epi8(
                            _mm256_and_si256(_mm256_loadu_si256((const __m256i *)(first_at + at)), first_mask),
                            first),
                        _mm256_cmpeq_epi8(
                            _mm256_and_si256(_mm256_loadu_si256((const __m256i *)(second_at + at)), second_mask),
                            second)),
                    _mm256_cmpeq_epi8(
                        _mm256_and_si256(_mm256_loadu_si256((const __m256i *)(third_at + at)), third_mask), third));
            }

            const __m256i any = _mm256_or_si256(found[0], found[1]);
            if (_mm256_testz_si256(any, any)) {
                if (position == last)
                    return (places << 2) | INDEX_FOLD_SCAN_END;
                continue;
            }

            const uint64_t candidates = (uint64_t)(uint32_t)_mm256_movemask_epi8(found[0]) |
                                        (uint64_t)(uint32_t)_mm256_movemask_epi8(found[1]) << 32;
            return ((position + __builtin_ctzll(candidates)) << 2) | INDEX_FOLD_SCAN_CANDIDATE;
        }
    }

    if (places < 16)
        return INDEX_FOLD_SCAN_END;

    const __m128i first = _mm_set1_epi8((char)probes->bytes[0]);
    const __m128i second = _mm_set1_epi8((char)probes->bytes[1]);
    const __m128i third = _mm_set1_epi8((char)probes->bytes[2]);

    const __m128i first_mask = _mm_set1_epi8((char)probes->masks[0]);
    const __m128i second_mask = _mm_set1_epi8((char)probes->masks[1]);
    const __m128i third_mask = _mm_set1_epi8((char)probes->masks[2]);

    for (int64_t position = 0;; position = position + 16 < places - 16 ? position + 16 : places - 16) {
        const __m128i found = _mm_and_si128(
            _mm_and_si128(
                _mm_cmpeq_epi8(_mm_and_si128(_mm_loadu_si128((const __m128i *)(first_at + position)), first_mask),
                               first),
                _mm_cmpeq_epi8(_mm_and_si128(_mm_loadu_si128((const __m128i *)(second_at + position)), second_mask),
                               second)),
            _mm_cmpeq_epi8(_mm_and_si128(_mm_loadu_si128((const __m128i *)(third_at + position)), third_mask),
                           third));

        const uint32_t candidates = (uint32_t)_mm_movemask_epi8(found);
        if (candidates != 0)
            return ((position + __builtin_ctz(candidates)) << 2) | INDEX_FOLD_SCAN_CANDIDATE;
        if (position == places - 16)
            return (places << 2) | INDEX_FOLD_SCAN_END;
    }
}
