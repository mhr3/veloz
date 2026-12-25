//go:build ignore

/**
 * Arm NEON scan kernels for the Unicode case-insensitive substring search
 * that has its control flow in Go (scan.go).
 *
 * A kernel looks for the window of the needle that Go picked: it folds the
 * haystack 32 bytes at a time with the rules of one script and reports the
 * first place where the folded bytes are the window. It also reports the
 * first chunk with a character its fold does not do. Everything else is in
 * Go: the choice of the window, the check of what is around a candidate,
 * the characters a fold does not do, and the end of the haystack.
 *
 * The folds and the alarms of the scripts are the ones of StringZilla 5.0.5
 * (utf8_uncased_search_neon.c). The scan loop is new, and so is the ASCII
 * kernel with an alarm. A few rules are not as they are there, for they made
 * it miss a match:
 *  - the Armenian fold took any byte from B1 on behind a D4 for the second
 *    byte of a letter, which a lead byte behind a D4 that is alone is not
 *  - the Vietnamese fold took any byte behind a C4, a C5 and the first two
 *    bytes of a letter with an E1 for a byte of a letter, which a byte behind
 *    a character that is cut off is not
 *  - the Vietnamese alarm did not have 'Ŀ' and 'Ÿ', which fold to a letter
 *    with another lead byte
 *  - the Western fold left a 'ß' with a byte in each of the two registers
 *    half folded
 *
 * An alarm also knows the folding the search is under: some characters need
 * it under the full folding alone.
 *
 * SPDX-License-Identifier: Apache-2.0
 */

#include <arm_neon.h>
#include <stddef.h>
#include <stdint.h>

typedef uint8_t sz_u8_t;
typedef uint32_t sz_u32_t;
typedef size_t sz_size_t;

#define SZ_HELPER_AUTO static inline __attribute__((always_inline, unused))
#define SZ_HELPER_INLINE static inline __attribute__((always_inline, unused))
#define sz_unused_(x) ((void)(x))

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

/* The tables of the folds. */

/**
 *  Per-codepoint Latin Extended-A fold deltas after a C4/C5 lead, indexed by the continuation
 *  byte's low 6 bits (`text & 0x3F`). Entry value is the in-place add: 0 = identity, 1 = fold by
 *  +1. The cross-block irregulars that the case-fold tables flag with 0x80 ('İ' C4 B0, 'Ŀ' C4 BF,
 *  'Ÿ' C5 B8, 'ſ' C5 BF) are 0 here because the alarm routes them to the danger-zone handler, so
 *  the fold leaves them untouched. Same parity that the explicit range checks used to compute, but
 *  resolved in one `vqtbl4q_u8` per lead family. Verified against the serial reference in tests.
 */
static sz_u8_t const sz_utf8_uncased_central_c4_deltas_lut_[64] = {
    1, 0, 1, 0, 1, 0, 1, 0, 1, 0, 1, 0, 1, 0, 1, 0, // C4 80-8F: 'Ā'-'ď' even-parity pairs
    1, 0, 1, 0, 1, 0, 1, 0, 1, 0, 1, 0, 1, 0, 1, 0, // C4 90-9F
    1, 0, 1, 0, 1, 0, 1, 0, 1, 0, 1, 0, 1, 0, 1, 0, // C4 A0-AF
    0, 0, 1, 0, 1, 0, 1, 0, 0, 1, 0, 1, 0, 1, 0, 0, // C4 B0-BF: 'İ'/'ĸ'/'Ŀ' caseless or cross-block
};
static sz_u8_t const sz_utf8_uncased_central_c5_deltas_lut_[64] = {
    0, 1, 0, 1, 0, 1, 0, 1, 0, 0, 1, 0, 1, 0, 1, 0, // C5 80-8F: odd head, 'ŉ' (C5 89) irregular -> 0
    1, 0, 1, 0, 1, 0, 1, 0, 1, 0, 1, 0, 1, 0, 1, 0, // C5 90-9F
    1, 0, 1, 0, 1, 0, 1, 0, 1, 0, 1, 0, 1, 0, 1, 0, // C5 A0-AF
    1, 0, 1, 0, 1, 0, 1, 0, 0, 1, 0, 1, 0, 1, 0, 0, // C5 B0-BF: 'Ÿ'/'ſ' cross-block -> 0
};

/**
 *  Monotonic-Greek second-byte fold deltas after a CE lead, indexed by `text & 0x3F`. The deltas
 *  the per-rule range checks used to assemble, resolved in one `vqtbl4q_u8`:
 *  'Ά' (86) +0x26, 'Έ'-'Ί' (88-8A) +0x25, 'Ύ'/'Ώ' (8E-8F) −1, 'Α'-'Ο' (91-9F) +0x20,
 *  'Π'-'Ω' (A0-A9) and 'Ϊ'/'Ϋ' (AA-AB) −0x20. 'Ό' (8C) keeps its byte (lead-only change).
 */
static sz_u8_t const sz_utf8_uncased_greek_ce_deltas_lut_[64] = {
    0,    0,    0,    0,    0,    0,    0x26, 0,
    0x25, 0x25, 0x25, 0,    0,    0,    0xFF, 0xFF, // CE 80-8F
    0,    0x20, 0x20, 0x20, 0x20, 0x20, 0x20, 0x20,
    0x20, 0x20, 0x20, 0x20, 0x20, 0x20, 0x20, 0x20, // CE 90-9F
    0xE0, 0xE0, 0xE0, 0xE0, 0xE0, 0xE0, 0xE0, 0xE0,
    0xE0, 0xE0, 0xE0, 0xE0, 0,    0,    0,    0, // CE A0-AF
    0,    0,    0,    0,    0,    0,    0,    0,
    0,    0,    0,    0,    0,    0,    0,    0, // CE B0-BF (already lowercase)
};

/**
 *  Lead-promotion flags (+1, CE → CF) for the second-byte classes whose lowercase lands in the CF
 *  block: 'Ό' (8C), 'Ύ'/'Ώ' (8E-8F), 'Π'-'Ω' (A0-A9), 'Ϊ'/'Ϋ' (AA-AB). 'Α'-'Ο' (91-9F) stay
 *  under CE, so they do not promote. Propagated one lane back through `next_bytes` onto the lead.
 */
static sz_u8_t const sz_utf8_uncased_greek_ce_promotes_lut_[64] = {
    0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1, 0, 1, 1, // CE 80-8F: 8C, 8E, 8F promote
    0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, // CE 90-9F: stay under CE
    1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 0, 0, 0, 0, // CE A0-AB: promote to CF
    0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, // CE B0-BF
};

/* What the folds and the alarms are made of. */

/* What is added to a byte to fold it, by the byte less 0x40: 0x20 for 'A' to 'Z' */
static const uint8_t index_fold_ascii_deltas[32] = {
    0,  32, 32, 32, 32, 32, 32, 32, 32, 32, 32, 32, 32, 32, 32, 32,
    32, 32, 32, 32, 32, 32, 32, 32, 32, 32, 32, 0,  0,  0,  0,  0,
};

/*
 * ASCII folding primitive used by every NEON script kernel: one lookup for
 * what to add, as the ascii package has it. A byte that is not within 32 of
 * 0x40 is past the table, and the lookup has zero for it.
 */
SZ_HELPER_AUTO uint8x16_t sz_utf8_fold_neon_ascii_(uint8x16_t source) {
    const uint8x16x2_t deltas = vld1q_u8_x2(index_fold_ascii_deltas);
    return vaddq_u8(source, vqtbl2q_u8(deltas, vsubq_u8(source, vdupq_n_u8(0x40))));
}

/**
 *  @brief Collapses two 16-byte comparison results into a 32-bit movemask, one bit per byte.
 *      Lane `i` of the low register sets bit `i`, lane `j` of the high register sets bit `16 + j`.
 *
 *  NEON has no `VPMOVMSKB`, so each register is AND-ed with the per-lane bit weights
 *  {1, 2, 4, ..., 128} repeated across the two 8-byte halves, then `vaddv_u8` horizontally sums
 *  each half into its 8 packed bits. Unlike the `vshrn` nibble trick (4 bits per byte), this
 *  yields exactly ONE bit per byte, so the probe filter's scalar shifts by runtime probe offsets
 *  port from the AVX2 driver unchanged.
 */
SZ_HELPER_INLINE sz_u32_t sz_utf8_uncased_neon_movemask_u8x16x2_(uint8x16_t low_cmp_u8x16, uint8x16_t high_cmp_u8x16) {
    // MSVC's ARM64 `uint8x16_t` is a `__n128` struct that rejects scalar brace-init, so load from `.rodata`.
    static sz_u8_t const bit_weights[16] = {1, 2, 4, 8, 16, 32, 64, 128, 1, 2, 4, 8, 16, 32, 64, 128};
    uint8x16_t const bit_weights_u8x16 = vld1q_u8(bit_weights);
    uint8x16_t low_bits_u8x16 = vandq_u8(low_cmp_u8x16, bit_weights_u8x16);
    uint8x16_t high_bits_u8x16 = vandq_u8(high_cmp_u8x16, bit_weights_u8x16);
    sz_u32_t low_mask = (sz_u32_t)vaddv_u8(vget_low_u8(low_bits_u8x16)) |
                        ((sz_u32_t)vaddv_u8(vget_high_u8(low_bits_u8x16)) << 8);
    sz_u32_t high_mask = (sz_u32_t)vaddv_u8(vget_low_u8(high_bits_u8x16)) |
                         ((sz_u32_t)vaddv_u8(vget_high_u8(high_bits_u8x16)) << 8);
    return low_mask | (high_mask << 16);
}

/**
 *  @brief Detects bytes in the unsigned range [range_start, range_start + range_length).
 *      NEON has unsigned byte compares, so `(x − start) < length` is one wrap-around subtraction
 *      plus one `VCLT`: bytes below `start` wrap above `length` and drop out.
 */
SZ_HELPER_INLINE uint8x16_t sz_utf8_uncased_neon_in_byte_range_u8x16_(uint8x16_t values_u8x16, sz_u8_t range_start,
                                                                      sz_u8_t range_length) {
    return vcltq_u8(vsubq_u8(values_u8x16, vdupq_n_u8(range_start)), vdupq_n_u8(range_length));
}

/**
 *  @brief Shifts the 32 chunk bytes right by one lane, so lane `i` holds byte `i − 1`. Lane 0 of
 *      the low register receives zero; lane 0 of the high register receives the low register's
 *      lane 15 - the carry across the internal 16-byte boundary. Vector-domain equivalent of
 *      Ice Lake's `k-mask << 1` and AVX2's `VPERM2I128` + `VPALIGNR`.
 *
 *      The zero fill at lane 0 is correct because a real match starts on a character boundary
 *      where the lead byte's fold never needs its predecessor; the candidate-window re-fold uses
 *      the same zero-predecessor convention, so both agree at every real match position.
 */
SZ_HELPER_INLINE uint8x16x2_t sz_utf8_uncased_neon_previous_bytes_u8x16x2_(uint8x16x2_t source_u8x16x2) {
    uint8x16_t const zero_u8x16 = vdupq_n_u8(0x00);
    uint8x16x2_t result_u8x16x2;
    result_u8x16x2.val[0] = vextq_u8(zero_u8x16, source_u8x16x2.val[0], 15);
    result_u8x16x2.val[1] = vextq_u8(source_u8x16x2.val[0], source_u8x16x2.val[1], 15);
    return result_u8x16x2;
}

/**
 *  @brief Shifts the 32 chunk bytes left by one lane, so lane `i` holds byte `i + 1`. Lane 15 of
 *      the high register receives zero; lane 15 of the low register receives the high register's
 *      lane 0. Vector-domain equivalent of Ice Lake's `k-mask >> 1`.
 */
SZ_HELPER_INLINE uint8x16x2_t sz_utf8_uncased_neon_next_bytes_u8x16x2_(uint8x16x2_t source_u8x16x2) {
    uint8x16_t const zero_u8x16 = vdupq_n_u8(0x00);
    uint8x16x2_t result_u8x16x2;
    result_u8x16x2.val[0] = vextq_u8(source_u8x16x2.val[0], source_u8x16x2.val[1], 1);
    result_u8x16x2.val[1] = vextq_u8(source_u8x16x2.val[1], zero_u8x16, 1);
    return result_u8x16x2;
}

/** @brief First N bits set, defined for `n == 32` (where `(1u << n) − 1` is undefined). */
SZ_HELPER_INLINE sz_u32_t sz_utf8_uncased_neon_mask_until_(sz_size_t n) {
    return n >= 32 ? 0xFFFFFFFFu : ((sz_u32_t)1 << n) - 1;
}

/**
 *  @brief Fold a 32-byte chunk using ASCII case folding rules.
 *  @sa sz_utf8_uncased_rune_ascii_invariant_k
 */
SZ_HELPER_AUTO uint8x16x2_t sz_utf8_uncased_search_neon_ascii_fold_u8x16x2_(uint8x16x2_t text_u8x16x2) {
    uint8x16x2_t result_u8x16x2;
    // Only fold bytes in range A-Z; the masked add stays branch-free across both registers
    result_u8x16x2.val[0] = sz_utf8_fold_neon_ascii_(text_u8x16x2.val[0]);
    result_u8x16x2.val[1] = sz_utf8_fold_neon_ascii_(text_u8x16x2.val[1]);
    return result_u8x16x2;
}

/* The fold and the alarm of each script. */

/*
 * Whether an alarm goes off: a lane of `danger` is set, or one of `full_danger`,
 * which counts under the full folding alone. `full_fold` is all ones under the
 * full folding and zero under the simple one.
 */
SZ_HELPER_INLINE sz_u32_t index_fold_any_danger_(uint8x16_t danger, uint8x16_t full_danger, sz_u32_t full_fold) {
    /* A lane of `full_danger` becomes a one, the bit that is left out under the simple folding */
    return vmaxvq_u8(vorrq_u8(danger, vshrq_n_u8(full_danger, 7))) & (0xFE | full_fold);
}

/**
 *  @brief Fold a 32-byte chunk using Western European case-folding rules.
 *  @sa sz_utf8_uncased_rune_safe_western_europe_k
 *
 *  Handles ASCII A-Z, the Latin-1 Supplement uppercase range 'À'-'Þ' (C3 80-9E → +0x20,
 *  excluding the caseless '×' C3 97), and 'ß' (U+00DF, C3 9F) → "ss" where BOTH bytes of the
 *  pair become 's' so the folded image matches the needle's "ss".
 */
SZ_HELPER_INLINE uint8x16x2_t sz_utf8_uncased_search_neon_western_europe_fold_u8x16x2_(uint8x16x2_t text_u8x16x2) {
    uint8x16x2_t result_u8x16x2 = sz_utf8_uncased_search_neon_ascii_fold_u8x16x2_(text_u8x16x2);
    uint8x16x2_t previous_bytes_u8x16x2 = sz_utf8_uncased_neon_previous_bytes_u8x16x2_(text_u8x16x2);

    // 1. Handle Eszett: 'ß' (U+00DF, C3 9F) → "ss" (U+0073 U+0073, 73 73): the second-byte
    //    flag propagates one lane back to also rewrite the C3 lead. That is from the first lane
    //    of the high register to the last lane of the low one too, so the flags of both
    //    registers are there before they are shifted.
    //
    //    Not as StringZilla has it, which shifts the flags of each register alone and leaves a
    //    'ß' with a byte in each register half folded. Its alarm has every 'ß', so it did not
    //    show; under the simple folding the alarm does not go off for one.
    uint8x16x2_t is_eszett_second_u8x16x2;
    for (sz_size_t register_index = 0; register_index != 2; ++register_index)
        is_eszett_second_u8x16x2.val[register_index] =
            vandq_u8(vceqq_u8(previous_bytes_u8x16x2.val[register_index], vdupq_n_u8(0xC3)),
                     vceqq_u8(text_u8x16x2.val[register_index], vdupq_n_u8(0x9F)));
    uint8x16x2_t is_eszett_lead_u8x16x2 = sz_utf8_uncased_neon_next_bytes_u8x16x2_(is_eszett_second_u8x16x2);

    for (sz_size_t register_index = 0; register_index != 2; ++register_index) {
        uint8x16_t text_u8x16 = text_u8x16x2.val[register_index];
        uint8x16_t previous_bytes_u8x16 = previous_bytes_u8x16x2.val[register_index];
        uint8x16_t result_u8x16 = result_u8x16x2.val[register_index];
        uint8x16_t is_after_c3_u8x16 = vceqq_u8(previous_bytes_u8x16, vdupq_n_u8(0xC3));
        uint8x16_t is_eszett_second_u8x16 = is_eszett_second_u8x16x2.val[register_index];
        uint8x16_t is_eszett_u8x16 = vorrq_u8(is_eszett_second_u8x16, is_eszett_lead_u8x16x2.val[register_index]);
        result_u8x16 = vbslq_u8(is_eszett_u8x16, vdupq_n_u8('s'), result_u8x16);

        // 2. Handle Latin-1 supplement uppercase letters (C3 80-9E) → add 0x20,
        //    excluding '×' (C3 97, no case variant) and 'ß' (C3 9F, already handled above)
        uint8x16_t is_97_u8x16 = vceqq_u8(text_u8x16, vdupq_n_u8(0x97));
        uint8x16_t is_latin1_upper_u8x16 = vandq_u8(
            is_after_c3_u8x16, vbicq_u8(sz_utf8_uncased_neon_in_byte_range_u8x16_(text_u8x16, 0x80, 0x1F),
                                        vorrq_u8(is_eszett_second_u8x16, is_97_u8x16)));
        result_u8x16 = vaddq_u8(result_u8x16, vandq_u8(is_latin1_upper_u8x16, vdupq_n_u8(0x20)));
        result_u8x16x2.val[register_index] = result_u8x16;
    }
    return result_u8x16x2;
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
/* For `full_fold`, see index_fold_any_danger_ */
SZ_HELPER_INLINE sz_u32_t sz_utf8_uncased_search_neon_western_europe_alarm_u8x16x2_(uint8x16x2_t text_u8x16x2,
                                                                                      sz_u32_t full_fold) {
    // The driver only tests the danger mask for non-emptiness, so the whole alarm stays in the
    // byte-mask domain: every pattern is anchored at its SECOND byte, with the lead read from the
    // `previous` view and the third byte from the `next` view. AVX2's `movemask <</>> 1` predecessor
    // algebra becomes plain `vceqq` against those shifted views, and a single `vmaxvq_u8` over the
    // accumulated danger lanes replaces the dozen per-value horizontal reductions.
    uint8x16x2_t previous_u8x16x2 = sz_utf8_uncased_neon_previous_bytes_u8x16x2_(text_u8x16x2);
    uint8x16x2_t next_u8x16x2 = sz_utf8_uncased_neon_next_bytes_u8x16x2_(text_u8x16x2);

    uint8x16_t any_danger_u8x16 = vdupq_n_u8(0);
    uint8x16_t any_full_danger_u8x16 = vdupq_n_u8(0);
    for (sz_size_t register_index = 0; register_index != 2; ++register_index) {
        uint8x16_t text_u8x16 = text_u8x16x2.val[register_index];
        uint8x16_t previous_u8x16 = previous_u8x16x2.val[register_index];
        uint8x16_t next_u8x16 = next_u8x16x2.val[register_index];
        uint8x16_t is_after_c5_u8x16 = vceqq_u8(previous_u8x16, vdupq_n_u8(0xC5));

        uint8x16_t danger_u8x16 = vandq_u8( // Capital Sharp S & co (E1 BA 96-9E)
            vandq_u8(vceqq_u8(text_u8x16, vdupq_n_u8(0xBA)), vceqq_u8(previous_u8x16, vdupq_n_u8(0xE1))),
            sz_utf8_uncased_neon_in_byte_range_u8x16_(next_u8x16, 0x96, 0x09));
        danger_u8x16 = vorrq_u8( // Kelvin/Angstrom (E2 84 AA/AB)
            danger_u8x16,
            vandq_u8(vandq_u8(vceqq_u8(text_u8x16, vdupq_n_u8(0x84)), vceqq_u8(previous_u8x16, vdupq_n_u8(0xE2))),
                     vorrq_u8(vceqq_u8(next_u8x16, vdupq_n_u8(0xAA)), vceqq_u8(next_u8x16, vdupq_n_u8(0xAB)))));
        danger_u8x16 = vorrq_u8( // Ligatures (EF AC xx)
            danger_u8x16, vandq_u8(vceqq_u8(text_u8x16, vdupq_n_u8(0xAC)), vceqq_u8(previous_u8x16, vdupq_n_u8(0xEF))));
        danger_u8x16 = vorrq_u8( // Long S (C5 BF)
            danger_u8x16, vandq_u8(is_after_c5_u8x16, vceqq_u8(text_u8x16, vdupq_n_u8(0xBF))));
        danger_u8x16 = vorrq_u8( // 'Ÿ' (C5 B8) → 'ÿ' (C3 BF)
            danger_u8x16, vandq_u8(is_after_c5_u8x16, vceqq_u8(text_u8x16, vdupq_n_u8(0xB8))));
        // Sharp S (C3 9F), under the full folding alone: under the simple one it is equal to
        // itself and to its capital, and the window has "ss" for both, as the fold has for it
        any_full_danger_u8x16 = vorrq_u8(
            any_full_danger_u8x16,
            vandq_u8(vceqq_u8(text_u8x16, vdupq_n_u8(0x9F)), vceqq_u8(previous_u8x16, vdupq_n_u8(0xC3))));
        any_danger_u8x16 = vorrq_u8(any_danger_u8x16, danger_u8x16);
    }
    return index_fold_any_danger_(any_danger_u8x16, any_full_danger_u8x16, full_fold);
}

/**
 *  @brief Fold a 32-byte chunk using Central European case-folding rules.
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
SZ_HELPER_INLINE uint8x16x2_t sz_utf8_uncased_search_neon_central_europe_fold_u8x16x2_(uint8x16x2_t text_u8x16x2) {
    uint8x16x2_t result_u8x16x2 = sz_utf8_uncased_search_neon_ascii_fold_u8x16x2_(text_u8x16x2);
    uint8x16x2_t previous_bytes_u8x16x2 = sz_utf8_uncased_neon_previous_bytes_u8x16x2_(text_u8x16x2);
    uint8x16x4_t const c4_deltas_lut_u8x16x4 = vld1q_u8_x4(sz_utf8_uncased_central_c4_deltas_lut_);
    uint8x16x4_t const c5_deltas_lut_u8x16x4 = vld1q_u8_x4(sz_utf8_uncased_central_c5_deltas_lut_);

    for (sz_size_t register_index = 0; register_index != 2; ++register_index) {
        uint8x16_t text_u8x16 = text_u8x16x2.val[register_index];
        uint8x16_t previous_bytes_u8x16 = previous_bytes_u8x16x2.val[register_index];
        uint8x16_t result_u8x16 = result_u8x16x2.val[register_index];
        uint8x16_t is_after_c3_u8x16 = vceqq_u8(previous_bytes_u8x16, vdupq_n_u8(0xC3));
        uint8x16_t is_after_c4_u8x16 = vceqq_u8(previous_bytes_u8x16, vdupq_n_u8(0xC4));
        uint8x16_t is_after_c5_u8x16 = vceqq_u8(previous_bytes_u8x16, vdupq_n_u8(0xC5));
        uint8x16_t is_continuation_u8x16 = vcltq_u8(vsubq_u8(text_u8x16, vdupq_n_u8(0x80)), vdupq_n_u8(0x40));

        // 1. Latin-1 Supplement: C3 80-9E → +0x20, except '×' (C3 97)
        uint8x16_t is_latin1_upper_u8x16 = vandq_u8(
            is_after_c3_u8x16, vbicq_u8(sz_utf8_uncased_neon_in_byte_range_u8x16_(text_u8x16, 0x80, 0x1F),
                                        vceqq_u8(text_u8x16, vdupq_n_u8(0x97))));
        result_u8x16 = vaddq_u8(result_u8x16, vandq_u8(is_latin1_upper_u8x16, vdupq_n_u8(0x20)));

        // 2. Latin Extended-A: one `vqtbl4q_u8` per lead family resolves the +1 parity that the
        //    range/odd-parity checks used to assemble. The `is_continuation` mask drops bytes
        //    outside [0x80, 0xBF] that `text & 0x3F` would otherwise alias onto a folding index.
        uint8x16_t delta_indices_u8x16 = vandq_u8(text_u8x16, vdupq_n_u8(0x3F));
        uint8x16_t fold_extended_u8x16 = vorrq_u8(
            vandq_u8(vqtbl4q_u8(c4_deltas_lut_u8x16x4, delta_indices_u8x16), is_after_c4_u8x16),
            vandq_u8(vqtbl4q_u8(c5_deltas_lut_u8x16x4, delta_indices_u8x16), is_after_c5_u8x16));
        fold_extended_u8x16 = vandq_u8(fold_extended_u8x16, is_continuation_u8x16);
        result_u8x16 = vaddq_u8(result_u8x16, fold_extended_u8x16);
        result_u8x16x2.val[register_index] = result_u8x16;
    }
    return result_u8x16x2;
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
/* For `full_fold`, see index_fold_any_danger_ */
SZ_HELPER_INLINE sz_u32_t sz_utf8_uncased_search_neon_central_europe_alarm_u8x16x2_(uint8x16x2_t text_u8x16x2,
                                                                                      sz_u32_t full_fold) {
    // Byte-mask danger detection anchored at the second byte; the lead comes from the `previous`
    // view. All pairs are two-byte, so no `next` lookup is needed, and one `vmaxvq_u8` gates the
    // driver's danger branch in place of seven per-value movemasks.
    uint8x16x2_t previous_u8x16x2 = sz_utf8_uncased_neon_previous_bytes_u8x16x2_(text_u8x16x2);

    uint8x16_t any_danger_u8x16 = vdupq_n_u8(0);
    uint8x16_t any_full_danger_u8x16 = vdupq_n_u8(0);
    for (sz_size_t register_index = 0; register_index != 2; ++register_index) {
        uint8x16_t text_u8x16 = text_u8x16x2.val[register_index];
        uint8x16_t previous_u8x16 = previous_u8x16x2.val[register_index];
        uint8x16_t is_after_c4_u8x16 = vceqq_u8(previous_u8x16, vdupq_n_u8(0xC4));
        uint8x16_t is_after_c5_u8x16 = vceqq_u8(previous_u8x16, vdupq_n_u8(0xC5));

        uint8x16_t danger_u8x16 = vandq_u8( // Kelvin (E2 84 AA)
            vceqq_u8(text_u8x16, vdupq_n_u8(0x84)), vceqq_u8(previous_u8x16, vdupq_n_u8(0xE2)));
        // Sharp S (C3 9F) and Dotted I (C4 B0), under the full folding alone: under the simple
        // one no other character is equal to them, and no window has them
        any_full_danger_u8x16 = vorrq_u8(
            any_full_danger_u8x16,
            vandq_u8(vceqq_u8(text_u8x16, vdupq_n_u8(0x9F)), vceqq_u8(previous_u8x16, vdupq_n_u8(0xC3))));
        any_full_danger_u8x16 = vorrq_u8(
            any_full_danger_u8x16, vandq_u8(is_after_c4_u8x16, vceqq_u8(text_u8x16, vdupq_n_u8(0xB0))));
        danger_u8x16 = vorrq_u8( // 'Ŀ' (C4 BF) → 'ŀ' (C5 80), crosses lead bytes
            danger_u8x16, vandq_u8(is_after_c4_u8x16, vceqq_u8(text_u8x16, vdupq_n_u8(0xBF))));
        danger_u8x16 = vorrq_u8( // Long S (C5 BF)
            danger_u8x16, vandq_u8(is_after_c5_u8x16, vceqq_u8(text_u8x16, vdupq_n_u8(0xBF))));
        danger_u8x16 = vorrq_u8( // 'Ÿ' (C5 B8) → 'ÿ' (C3 BF)
            danger_u8x16, vandq_u8(is_after_c5_u8x16, vceqq_u8(text_u8x16, vdupq_n_u8(0xB8))));
        danger_u8x16 = vorrq_u8( // Ligatures (EF AC xx)
            danger_u8x16, vandq_u8(vceqq_u8(text_u8x16, vdupq_n_u8(0xAC)), vceqq_u8(previous_u8x16, vdupq_n_u8(0xEF))));
        any_danger_u8x16 = vorrq_u8(any_danger_u8x16, danger_u8x16);
    }
    return index_fold_any_danger_(any_danger_u8x16, any_full_danger_u8x16, full_fold);
}

/**
 *  @brief Fold a 32-byte chunk using Cyrillic case-folding rules.
 *  @sa sz_utf8_uncased_rune_safe_cyrillic_k
 *
 *  Basic Cyrillic has a clean high-nibble pattern on the second byte after a D0 lead:
 *  8x → +0x10 ('Ѐ'-'Џ' land in the D1 block), 9x → +0x20 ('А'-'П' stay under D0),
 *  Ax → −0x20 ('Р'-'Я' land in the D1 block), Bx → 0 (already lowercase). One `vqtbl1q_u8`
 *  lookup over a 16-entry table replaces 3 range comparisons + 3 masked adds. Extended Cyrillic
 *  (D2/D3) needles are BANNED at classification time, so only D0 continuations need folding.
 */
SZ_HELPER_INLINE uint8x16x2_t sz_utf8_uncased_search_neon_cyrillic_fold_u8x16x2_(uint8x16x2_t text_u8x16x2) {
    uint8x16x2_t result_u8x16x2 = sz_utf8_uncased_search_neon_ascii_fold_u8x16x2_(text_u8x16x2);
    uint8x16x2_t previous_bytes_u8x16x2 = sz_utf8_uncased_neon_previous_bytes_u8x16x2_(text_u8x16x2);
    uint8x16x2_t next_bytes_u8x16x2 = sz_utf8_uncased_neon_next_bytes_u8x16x2_(text_u8x16x2);

    // Second-byte offsets keyed by the high nibble: 8 → +0x10, 9 → +0x20, A → −0x20 (0xE0)
    static sz_u8_t const cyrillic_offset_lut[16] = {0, 0, 0, 0, 0, 0, 0, 0, 0x10, 0x20, 0xE0, 0, 0, 0, 0, 0};
    uint8x16_t const cyrillic_offset_lut_u8x16 = vld1q_u8(cyrillic_offset_lut);

    for (sz_size_t register_index = 0; register_index != 2; ++register_index) {
        uint8x16_t text_u8x16 = text_u8x16x2.val[register_index];
        uint8x16_t previous_bytes_u8x16 = previous_bytes_u8x16x2.val[register_index];
        uint8x16_t next_bytes_u8x16 = next_bytes_u8x16x2.val[register_index];
        uint8x16_t result_u8x16 = result_u8x16x2.val[register_index];
        uint8x16_t is_after_d0_u8x16 = vceqq_u8(previous_bytes_u8x16, vdupq_n_u8(0xD0));

        uint8x16_t high_nibbles_u8x16 = vshrq_n_u8(text_u8x16, 4);
        uint8x16_t offsets_u8x16 = vqtbl1q_u8(cyrillic_offset_lut_u8x16, high_nibbles_u8x16);
        result_u8x16 = vaddq_u8(result_u8x16, vandq_u8(is_after_d0_u8x16, offsets_u8x16));

        // Lead fixup: 'Ѐ'-'Џ' (seconds 80-8F) and 'Р'-'Я' (seconds A0-AF) have lowercase in the D1
        // block, so their D0 lead takes a masked +1; 'А'-'П' (seconds 90-9F) stay under D0
        uint8x16_t is_d0_u8x16 = vceqq_u8(text_u8x16, vdupq_n_u8(0xD0));
        uint8x16_t needs_d1_u8x16 = vandq_u8(
            is_d0_u8x16, vorrq_u8(sz_utf8_uncased_neon_in_byte_range_u8x16_(next_bytes_u8x16, 0x80, 0x10),
                                  sz_utf8_uncased_neon_in_byte_range_u8x16_(next_bytes_u8x16, 0xA0, 0x10)));
        result_u8x16 = vaddq_u8(result_u8x16, vandq_u8(needs_d1_u8x16, vdupq_n_u8(0x01)));
        result_u8x16x2.val[register_index] = result_u8x16;
    }
    return result_u8x16x2;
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
SZ_HELPER_INLINE sz_u32_t sz_utf8_uncased_search_neon_cyrillic_alarm_u8x16x2_(uint8x16x2_t text_u8x16x2,
                                                                                sz_u32_t load_mask) {
    sz_unused_(load_mask); // Present for the shared `sz_utf8_uncased_alarm_u8x16x2_t` signature

    // E1 B2 is dangerous only when the third (next) byte folds, i.e. lands in 80-88. Anchored at the
    // B2 second byte: lead from `previous`, third from `next`, gated by one `vmaxvq_u8`.
    uint8x16x2_t previous_u8x16x2 = sz_utf8_uncased_neon_previous_bytes_u8x16x2_(text_u8x16x2);
    uint8x16x2_t next_u8x16x2 = sz_utf8_uncased_neon_next_bytes_u8x16x2_(text_u8x16x2);

    uint8x16_t any_danger_u8x16 = vdupq_n_u8(0);
    for (sz_size_t register_index = 0; register_index != 2; ++register_index) {
        uint8x16_t danger_u8x16 = vandq_u8(
            vandq_u8(vceqq_u8(text_u8x16x2.val[register_index], vdupq_n_u8(0xB2)),
                     vceqq_u8(previous_u8x16x2.val[register_index], vdupq_n_u8(0xE1))),
            sz_utf8_uncased_neon_in_byte_range_u8x16_(next_u8x16x2.val[register_index], 0x80, 0x09));
        any_danger_u8x16 = vorrq_u8(any_danger_u8x16, danger_u8x16);
    }
    return vmaxvq_u8(any_danger_u8x16);
}

/**
 *  @brief Fold a 32-byte chunk using Armenian case-folding rules.
 *  @sa sz_utf8_uncased_rune_safe_armenian_k
 *
 *  Armenian uppercase spans two lead bytes and folds into three target blocks:
 *  - D4 B1-BF: 'Ա'-'Ձ' → D5 A1-AF 'ա'-'ձ' (second −0x10, lead D4 → D5)
 *  - D5 80-8F: 'Ղ'-'Տ' → D5 B0-BF 'ղ'-'տ' (second +0x30, lead unchanged)
 *  - D5 90-96: 'Ր'-'Ֆ' → D6 80-86 'ր'-'ֆ' (second −0x10, lead D5 → D6)
 *
 *  Both lead rewrites are a +1 increment (D4 → D5, D5 → D6), so the second-byte flags propagate
 *  one lane back through `next_bytes` and join the single merged offset add - all rule masks flag
 *  disjoint byte positions. The D4 range checks only the lower bound, mirroring the reference:
 *  valid continuation bytes never exceed BF.
 */
SZ_HELPER_INLINE uint8x16x2_t sz_utf8_uncased_search_neon_armenian_fold_u8x16x2_(uint8x16x2_t text_u8x16x2) {
    uint8x16x2_t result_u8x16x2 = sz_utf8_uncased_search_neon_ascii_fold_u8x16x2_(text_u8x16x2);
    uint8x16x2_t previous_bytes_u8x16x2 = sz_utf8_uncased_neon_previous_bytes_u8x16x2_(text_u8x16x2);

    // The lead +1 bump comes from the SECOND byte's class shifted one lane forward, which must
    // cross the internal boundary - so the two per-register `is_minus_10` masks are assembled
    // first, then a single 32-byte `next_bytes` carries the high register's lane 0 to lane 15.
    uint8x16x2_t is_minus_10_u8x16x2;
    uint8x16x2_t is_d5_low_u8x16x2;
    for (sz_size_t register_index = 0; register_index != 2; ++register_index) {
        uint8x16_t text_u8x16 = text_u8x16x2.val[register_index];
        uint8x16_t previous_bytes_u8x16 = previous_bytes_u8x16x2.val[register_index];
        uint8x16_t is_after_d4_u8x16 = vceqq_u8(previous_bytes_u8x16, vdupq_n_u8(0xD4));
        uint8x16_t is_after_d5_u8x16 = vceqq_u8(previous_bytes_u8x16, vdupq_n_u8(0xD5));

        // Second-byte classes. The range ends at BF: behind a D4 that is alone, a lead byte is
        // no second byte
        uint8x16_t is_d4_upper_u8x16 = vandq_u8(is_after_d4_u8x16, //
                                                sz_utf8_uncased_neon_in_byte_range_u8x16_(text_u8x16, 0xB1, 0x0F));
        uint8x16_t is_d5_low_u8x16 = vandq_u8(is_after_d5_u8x16, //
                                              sz_utf8_uncased_neon_in_byte_range_u8x16_(text_u8x16, 0x80, 0x10));
        uint8x16_t is_d5_high_u8x16 = vandq_u8(is_after_d5_u8x16, //
                                               sz_utf8_uncased_neon_in_byte_range_u8x16_(text_u8x16, 0x90, 0x07));
        is_minus_10_u8x16x2.val[register_index] = vorrq_u8(is_d4_upper_u8x16, is_d5_high_u8x16);
        is_d5_low_u8x16x2.val[register_index] = is_d5_low_u8x16;
    }

    uint8x16x2_t lead_plus_one_u8x16x2 = sz_utf8_uncased_neon_next_bytes_u8x16x2_(is_minus_10_u8x16x2);
    for (sz_size_t register_index = 0; register_index != 2; ++register_index) {
        // Disjoint positions merge into ONE offset vector and a single add
        uint8x16_t offsets_u8x16 = vandq_u8(is_minus_10_u8x16x2.val[register_index], vdupq_n_u8(0xF0));
        offsets_u8x16 = vorrq_u8(offsets_u8x16, vandq_u8(is_d5_low_u8x16x2.val[register_index], vdupq_n_u8(0x30)));
        offsets_u8x16 = vorrq_u8(offsets_u8x16, vandq_u8(lead_plus_one_u8x16x2.val[register_index], vdupq_n_u8(0x01)));
        result_u8x16x2.val[register_index] = vaddq_u8(result_u8x16x2.val[register_index], offsets_u8x16);
    }
    return result_u8x16x2;
}

/**
 *  @brief Alarm function for Armenian danger zone detection.
 *
 *  Detects positions where danger characters occur that require special handling:
 *  - D6 87: 'և' (U+0587) → "եւ" (D5 A5 D6 82), the Ech-Yiwn ligature (2 bytes → 4 bytes)
 *  - EF AC 93-97: presentation-form ligatures 'ﬓ'-'ﬗ' (U+FB13-U+FB17) → 2 codepoints each
 *
 *  The EF AC pair alarms without a third-byte refinement, exactly like the reference: the only
 *  EF AC neighbors are the Latin/Hebrew presentation forms, which never appear inside Armenian
 *  haystacks, so the coarser test costs nothing in practice.
 */
/* For `full_fold`, see index_fold_any_danger_ */
SZ_HELPER_INLINE sz_u32_t sz_utf8_uncased_search_neon_armenian_alarm_u8x16x2_(uint8x16x2_t text_u8x16x2,
                                                                                sz_u32_t full_fold) {
    // Two two-byte pairs anchored at their second byte; lead from `previous`, gated by `vmaxvq_u8`.
    uint8x16x2_t previous_u8x16x2 = sz_utf8_uncased_neon_previous_bytes_u8x16x2_(text_u8x16x2);

    uint8x16_t any_danger_u8x16 = vdupq_n_u8(0);
    uint8x16_t any_full_danger_u8x16 = vdupq_n_u8(0);
    for (sz_size_t register_index = 0; register_index != 2; ++register_index) {
        uint8x16_t text_u8x16 = text_u8x16x2.val[register_index];
        uint8x16_t previous_u8x16 = previous_u8x16x2.val[register_index];
        // Ech-Yiwn (D6 87), under the full folding alone: under the simple one no other
        // character is equal to it, and no window has it
        any_full_danger_u8x16 = vorrq_u8(
            any_full_danger_u8x16,
            vandq_u8(vceqq_u8(text_u8x16, vdupq_n_u8(0x87)), vceqq_u8(previous_u8x16, vdupq_n_u8(0xD6))));
        any_danger_u8x16 = vorrq_u8( // Ligatures (EF AC xx)
            any_danger_u8x16, vandq_u8(vceqq_u8(text_u8x16, vdupq_n_u8(0xAC)), vceqq_u8(previous_u8x16, vdupq_n_u8(0xEF))));
    }
    return index_fold_any_danger_(any_danger_u8x16, any_full_danger_u8x16, full_fold);
}

/**
 *  @brief Fold a 32-byte chunk using Greek case-folding rules.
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
 *  the Eszett rewrite in the Western European fold. The lead rewrites must cross the internal
 *  boundary, so the second-byte class masks are assembled per register first, then a single
 *  32-byte `next_bytes` carries the high register's lane 0 to the low register's lane 15.
 */
SZ_HELPER_INLINE uint8x16x2_t sz_utf8_uncased_search_neon_greek_fold_u8x16x2_(uint8x16x2_t text_u8x16x2) {
    uint8x16x2_t result_u8x16x2 = sz_utf8_uncased_search_neon_ascii_fold_u8x16x2_(text_u8x16x2);
    uint8x16x2_t previous_bytes_u8x16x2 = sz_utf8_uncased_neon_previous_bytes_u8x16x2_(text_u8x16x2);

    uint8x16x4_t const ce_deltas_lut_u8x16x4 = vld1q_u8_x4(sz_utf8_uncased_greek_ce_deltas_lut_);
    uint8x16x4_t const ce_promotes_lut_u8x16x4 = vld1q_u8_x4(sz_utf8_uncased_greek_ce_promotes_lut_);

    uint8x16x2_t promote_seconds_u8x16x2; // CE → CF (+1) second-byte flags, pre-shift
    uint8x16x2_t micro_seconds_u8x16x2;   // C2 → CE (+0x0C) micro-sign second flags, pre-shift
    uint8x16x2_t partial_offsets_u8x16x2; // every delta that does NOT need a cross-boundary shift

    for (sz_size_t register_index = 0; register_index != 2; ++register_index) {
        uint8x16_t text_u8x16 = text_u8x16x2.val[register_index];
        uint8x16_t previous_bytes_u8x16 = previous_bytes_u8x16x2.val[register_index];
        uint8x16_t is_after_ce_u8x16 = vceqq_u8(previous_bytes_u8x16, vdupq_n_u8(0xCE));
        uint8x16_t is_after_cf_u8x16 = vceqq_u8(previous_bytes_u8x16, vdupq_n_u8(0xCF));
        uint8x16_t is_after_c2_u8x16 = vceqq_u8(previous_bytes_u8x16, vdupq_n_u8(0xC2));
        uint8x16_t is_continuation_u8x16 = vcltq_u8(vsubq_u8(text_u8x16, vdupq_n_u8(0x80)), vdupq_n_u8(0x40));
        uint8x16_t after_ce_cont_u8x16 = vandq_u8(is_after_ce_u8x16, is_continuation_u8x16);
        uint8x16_t delta_indices_u8x16 = vandq_u8(text_u8x16, vdupq_n_u8(0x3F));

        // Second-byte deltas after CE and the matching CE → CF promotion flags come from two table
        // lookups; the `is_continuation` mask keeps `text & 0x3F` from aliasing onto a folding index
        uint8x16_t ce_delta_u8x16 = vandq_u8(vqtbl4q_u8(ce_deltas_lut_u8x16x4, delta_indices_u8x16),
                                             after_ce_cont_u8x16);
        promote_seconds_u8x16x2.val[register_index] = vandq_u8(vqtbl4q_u8(ce_promotes_lut_u8x16x4, delta_indices_u8x16),
                                                               after_ce_cont_u8x16);

        // Final sigma 'ς' (CF 82) and the micro sign's second byte (C2 B5)
        uint8x16_t is_final_sigma_u8x16 = vandq_u8(is_after_cf_u8x16, vceqq_u8(text_u8x16, vdupq_n_u8(0x82)));
        uint8x16_t is_micro_second_u8x16 = vandq_u8(is_after_c2_u8x16, vceqq_u8(text_u8x16, vdupq_n_u8(0xB5)));
        micro_seconds_u8x16x2.val[register_index] = is_micro_second_u8x16;

        uint8x16_t offsets_u8x16 = ce_delta_u8x16;
        offsets_u8x16 = vorrq_u8(offsets_u8x16, vandq_u8(is_final_sigma_u8x16, vdupq_n_u8(0x01)));
        offsets_u8x16 = vorrq_u8(offsets_u8x16, vandq_u8(is_micro_second_u8x16, vdupq_n_u8(0x07)));
        partial_offsets_u8x16x2.val[register_index] = offsets_u8x16;
    }

    // Propagate the lead rewrites back from the second-byte flags across the internal boundary
    uint8x16x2_t promote_lead_u8x16x2 = sz_utf8_uncased_neon_next_bytes_u8x16x2_(promote_seconds_u8x16x2);
    uint8x16x2_t micro_lead_u8x16x2 = sz_utf8_uncased_neon_next_bytes_u8x16x2_(micro_seconds_u8x16x2);
    for (sz_size_t register_index = 0; register_index != 2; ++register_index) {
        uint8x16_t offsets_u8x16 = partial_offsets_u8x16x2.val[register_index];
        offsets_u8x16 = vorrq_u8(offsets_u8x16, vandq_u8(promote_lead_u8x16x2.val[register_index], vdupq_n_u8(0x01)));
        offsets_u8x16 = vorrq_u8(offsets_u8x16, vandq_u8(micro_lead_u8x16x2.val[register_index], vdupq_n_u8(0x0C)));
        result_u8x16x2.val[register_index] = vaddq_u8(result_u8x16x2.val[register_index], offsets_u8x16);
    }
    return result_u8x16x2;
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
SZ_HELPER_INLINE sz_u32_t sz_utf8_uncased_search_neon_greek_alarm_u8x16x2_(uint8x16x2_t text_u8x16x2,
                                                                             sz_u32_t load_mask) {
    sz_unused_(load_mask); // Present for the shared `sz_utf8_uncased_alarm_u8x16x2_t` signature

    // Pair danger anchored at the second byte (lead from `previous`); the polytonic & archaic leads
    // E1/CD are blanket hazards flagged at their own lane. One `vmaxvq_u8` gates the danger branch.
    uint8x16x2_t previous_u8x16x2 = sz_utf8_uncased_neon_previous_bytes_u8x16x2_(text_u8x16x2);

    uint8x16_t any_danger_u8x16 = vdupq_n_u8(0);
    for (sz_size_t register_index = 0; register_index != 2; ++register_index) {
        uint8x16_t text_u8x16 = text_u8x16x2.val[register_index];
        uint8x16_t previous_u8x16 = previous_u8x16x2.val[register_index];

        // 'ΐ', 'ΰ' (CE 90 / CE B0)
        uint8x16_t second_90_or_b0_u8x16 = vorrq_u8(vceqq_u8(text_u8x16, vdupq_n_u8(0x90)),
                                                    vceqq_u8(text_u8x16, vdupq_n_u8(0xB0)));
        uint8x16_t danger_u8x16 = vandq_u8(vceqq_u8(previous_u8x16, vdupq_n_u8(0xCE)), second_90_or_b0_u8x16);

        // Greek symbols (CF 9x / CF Bx)
        uint8x16_t second_9x_u8x16 = vorrq_u8(
            vorrq_u8(vceqq_u8(text_u8x16, vdupq_n_u8(0x90)), vceqq_u8(text_u8x16, vdupq_n_u8(0x91))),
            vorrq_u8(vceqq_u8(text_u8x16, vdupq_n_u8(0x95)), vceqq_u8(text_u8x16, vdupq_n_u8(0x96))));
        uint8x16_t second_bx_u8x16 = vorrq_u8(
            vorrq_u8(vceqq_u8(text_u8x16, vdupq_n_u8(0xB0)), vceqq_u8(text_u8x16, vdupq_n_u8(0xB1))),
            vorrq_u8(vceqq_u8(text_u8x16, vdupq_n_u8(0xB4)), vceqq_u8(text_u8x16, vdupq_n_u8(0xB5))));
        danger_u8x16 = vorrq_u8(danger_u8x16, vandq_u8(vceqq_u8(previous_u8x16, vdupq_n_u8(0xCF)),
                                                       vorrq_u8(second_9x_u8x16, second_bx_u8x16)));

        // Ohm sign (E2 84 A6)
        danger_u8x16 = vorrq_u8(
            danger_u8x16, vandq_u8(vceqq_u8(text_u8x16, vdupq_n_u8(0x84)), vceqq_u8(previous_u8x16, vdupq_n_u8(0xE2))));

        // Blanket polytonic & archaic leads
        danger_u8x16 = vorrq_u8(
            danger_u8x16, vorrq_u8(vceqq_u8(text_u8x16, vdupq_n_u8(0xE1)), vceqq_u8(text_u8x16, vdupq_n_u8(0xCD))));
        any_danger_u8x16 = vorrq_u8(any_danger_u8x16, danger_u8x16);
    }
    return vmaxvq_u8(any_danger_u8x16);
}

/**
 *  @brief Fold a 32-byte chunk using Vietnamese case-folding rules.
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
SZ_HELPER_INLINE uint8x16x2_t sz_utf8_uncased_search_neon_vietnamese_fold_u8x16x2_(uint8x16x2_t text_u8x16x2) {
    uint8x16x2_t result_u8x16x2 = sz_utf8_uncased_search_neon_ascii_fold_u8x16x2_(text_u8x16x2);
    uint8x16x2_t previous_bytes_u8x16x2 = sz_utf8_uncased_neon_previous_bytes_u8x16x2_(text_u8x16x2);
    uint8x16x2_t previous2_bytes_u8x16x2 = sz_utf8_uncased_neon_previous_bytes_u8x16x2_(previous_bytes_u8x16x2);

    for (sz_size_t register_index = 0; register_index != 2; ++register_index) {
        uint8x16_t text_u8x16 = text_u8x16x2.val[register_index];
        uint8x16_t previous_bytes_u8x16 = previous_bytes_u8x16x2.val[register_index];
        uint8x16_t previous2_bytes_u8x16 = previous2_bytes_u8x16x2.val[register_index];
        uint8x16_t result_u8x16 = result_u8x16x2.val[register_index];
        uint8x16_t is_after_c3_u8x16 = vceqq_u8(previous_bytes_u8x16, vdupq_n_u8(0xC3));
        uint8x16_t is_after_c4_u8x16 = vceqq_u8(previous_bytes_u8x16, vdupq_n_u8(0xC4));
        uint8x16_t is_after_c5_u8x16 = vceqq_u8(previous_bytes_u8x16, vdupq_n_u8(0xC5));
        uint8x16_t is_after_c6_u8x16 = vceqq_u8(previous_bytes_u8x16, vdupq_n_u8(0xC6));

        // 1. Latin-1 Supplement: C3 80-9E → +0x20, except '×' (C3 97)
        uint8x16_t is_c3_target_u8x16 = vandq_u8(
            is_after_c3_u8x16, vbicq_u8(sz_utf8_uncased_neon_in_byte_range_u8x16_(text_u8x16, 0x80, 0x1F),
                                        vceqq_u8(text_u8x16, vdupq_n_u8(0x97))));

        // 2. Latin Extended-A: +1 on EVEN seconds, except the inverted sub-ranges C4 B9-BE and
        //    C5 00-88 (the unsigned `≤ 88` bound mirrors the reference) which fold ODD
        uint8x16_t is_odd_u8x16 = vceqq_u8(vandq_u8(text_u8x16, vdupq_n_u8(0x01)), vdupq_n_u8(0x01));
        uint8x16_t is_inverted_u8x16 = vorrq_u8(
            vandq_u8(is_after_c4_u8x16, sz_utf8_uncased_neon_in_byte_range_u8x16_(text_u8x16, 0xB9, 0x06)),
            vandq_u8(is_after_c5_u8x16, sz_utf8_uncased_neon_in_byte_range_u8x16_(text_u8x16, 0x00, 0x89)));
        uint8x16_t is_extended_even_u8x16 = vbicq_u8(
            vbicq_u8(vorrq_u8(is_after_c4_u8x16, is_after_c5_u8x16), is_inverted_u8x16), is_odd_u8x16);
        uint8x16_t fold_extended_u8x16 = vorrq_u8(is_extended_even_u8x16, vandq_u8(is_inverted_u8x16, is_odd_u8x16));

        // 3. Latin Extended-B: 'Ơ' (C6 A0) and 'Ư' (C6 AF) → +1
        uint8x16_t is_c6_target_u8x16 = vandq_u8(is_after_c6_u8x16, vorrq_u8(vceqq_u8(text_u8x16, vdupq_n_u8(0xA0)),
                                                                             vceqq_u8(text_u8x16, vdupq_n_u8(0xAF))));

        // 4. Latin Extended Additional: EVEN third bytes after an E1 B8-BB pair → +1,
        //    except the expanding E1 BA 96-9F block
        uint8x16_t is_after_e1_pair_u8x16 = vandq_u8(
            vceqq_u8(previous2_bytes_u8x16, vdupq_n_u8(0xE1)),
            sz_utf8_uncased_neon_in_byte_range_u8x16_(previous_bytes_u8x16, 0xB8, 0x04));
        uint8x16_t is_excluded_third_u8x16 = vandq_u8(
            vceqq_u8(previous_bytes_u8x16, vdupq_n_u8(0xBA)),
            sz_utf8_uncased_neon_in_byte_range_u8x16_(text_u8x16, 0x96, 0x0A));
        uint8x16_t fold_e1_u8x16 = vbicq_u8(vbicq_u8(is_after_e1_pair_u8x16, is_excluded_third_u8x16), is_odd_u8x16);

        // The rules that go by parity are for continuation bytes. Not as StringZilla has it,
        // which has them for any byte: behind a letter that is cut off they changed the lead
        // byte or the ASCII character that comes next.
        uint8x16_t is_continuation_u8x16 = vcltq_u8(vsubq_u8(text_u8x16, vdupq_n_u8(0x80)), vdupq_n_u8(0x40));
        uint8x16_t fold_parity_u8x16 = vandq_u8(is_continuation_u8x16, vorrq_u8(fold_extended_u8x16, fold_e1_u8x16));

        // Disjoint positions merge into ONE offset vector and a single add
        uint8x16_t is_plus_one_u8x16 = vorrq_u8(fold_parity_u8x16, is_c6_target_u8x16);
        uint8x16_t offsets_u8x16 = vorrq_u8(vandq_u8(is_c3_target_u8x16, vdupq_n_u8(0x20)),
                                            vandq_u8(is_plus_one_u8x16, vdupq_n_u8(0x01)));
        result_u8x16x2.val[register_index] = vaddq_u8(result_u8x16, offsets_u8x16);
    }
    return result_u8x16x2;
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
 *  reference bit-for-bit.
 */
/* For `full_fold`, see index_fold_any_danger_ */
SZ_HELPER_INLINE sz_u32_t sz_utf8_uncased_search_neon_vietnamese_alarm_u8x16x2_(uint8x16x2_t text_u8x16x2,
                                                                                  sz_u32_t full_fold) {
    // All hazards anchored at their second byte: lead from `previous`, the E1 BA expanding third
    // byte from `next`. The dense-E1 early exit is unnecessary now that the per-value movemasks are
    // gone - the whole alarm is a handful of `vceqq`/`vand` ops gated by one `vmaxvq_u8`.
    uint8x16x2_t previous_u8x16x2 = sz_utf8_uncased_neon_previous_bytes_u8x16x2_(text_u8x16x2);
    uint8x16x2_t next_u8x16x2 = sz_utf8_uncased_neon_next_bytes_u8x16x2_(text_u8x16x2);

    uint8x16_t any_danger_u8x16 = vdupq_n_u8(0);
    uint8x16_t any_full_danger_u8x16 = vdupq_n_u8(0);
    for (sz_size_t register_index = 0; register_index != 2; ++register_index) {
        uint8x16_t text_u8x16 = text_u8x16x2.val[register_index];
        uint8x16_t previous_u8x16 = previous_u8x16x2.val[register_index];
        uint8x16_t next_u8x16 = next_u8x16x2.val[register_index];

        uint8x16_t danger_u8x16 = vandq_u8( // E1 BA 96-9F (expanding third byte)
            vandq_u8(vceqq_u8(text_u8x16, vdupq_n_u8(0xBA)), vceqq_u8(previous_u8x16, vdupq_n_u8(0xE1))),
            sz_utf8_uncased_neon_in_byte_range_u8x16_(next_u8x16, 0x96, 0x0A));
        // Sharp S (C3 9F), under the full folding alone: under the simple one no other
        // character but its capital is equal to it, and no window has either
        any_full_danger_u8x16 = vorrq_u8(
            any_full_danger_u8x16,
            vandq_u8(vceqq_u8(text_u8x16, vdupq_n_u8(0x9F)), vceqq_u8(previous_u8x16, vdupq_n_u8(0xC3))));
        danger_u8x16 = vorrq_u8( // Long S (C5 BF)
            danger_u8x16, vandq_u8(vceqq_u8(text_u8x16, vdupq_n_u8(0xBF)), vceqq_u8(previous_u8x16, vdupq_n_u8(0xC5))));
        danger_u8x16 = vorrq_u8( // Ligatures (EF AC xx)
            danger_u8x16, vandq_u8(vceqq_u8(text_u8x16, vdupq_n_u8(0xAC)), vceqq_u8(previous_u8x16, vdupq_n_u8(0xEF))));
        danger_u8x16 = vorrq_u8( // Kelvin (E2 84 xx)
            danger_u8x16, vandq_u8(vceqq_u8(text_u8x16, vdupq_n_u8(0x84)), vceqq_u8(previous_u8x16, vdupq_n_u8(0xE2))));
        danger_u8x16 = vorrq_u8( // L with middle dot (C4 BF)
            danger_u8x16, vandq_u8(vceqq_u8(text_u8x16, vdupq_n_u8(0xBF)), vceqq_u8(previous_u8x16, vdupq_n_u8(0xC4))));
        danger_u8x16 = vorrq_u8( // Y with diaeresis (C5 B8)
            danger_u8x16, vandq_u8(vceqq_u8(text_u8x16, vdupq_n_u8(0xB8)), vceqq_u8(previous_u8x16, vdupq_n_u8(0xC5))));
        any_danger_u8x16 = vorrq_u8(any_danger_u8x16, danger_u8x16);
    }
    return index_fold_any_danger_(any_danger_u8x16, any_full_danger_u8x16, full_fold);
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
 *  SEQUENCE-START positions, mirroring the reference bit-for-bit.
 */
SZ_HELPER_INLINE sz_u32_t sz_utf8_uncased_search_neon_georgian_alarm_u8x16x2_(uint8x16x2_t text_u8x16x2,
                                                                                sz_u32_t load_mask) {
    sz_unused_(load_mask); // Padded loads zero absent bytes, so range compares are safe-negative

    // E1 B2 = Mtavruli; E1 82 refines on the A0-E5 third (next) byte for Asomtavruli; E2 B4 =
    // Nuskhuri. Anchored at the second byte (lead from `previous`), gated by one `vmaxvq_u8`.
    uint8x16x2_t previous_u8x16x2 = sz_utf8_uncased_neon_previous_bytes_u8x16x2_(text_u8x16x2);
    uint8x16x2_t next_u8x16x2 = sz_utf8_uncased_neon_next_bytes_u8x16x2_(text_u8x16x2);

    uint8x16_t any_danger_u8x16 = vdupq_n_u8(0);
    for (sz_size_t register_index = 0; register_index != 2; ++register_index) {
        uint8x16_t text_u8x16 = text_u8x16x2.val[register_index];
        uint8x16_t previous_u8x16 = previous_u8x16x2.val[register_index];
        uint8x16_t next_u8x16 = next_u8x16x2.val[register_index];
        uint8x16_t is_after_e1_u8x16 = vceqq_u8(previous_u8x16, vdupq_n_u8(0xE1));

        uint8x16_t danger_u8x16 = vandq_u8( // Mtavruli (E1 B2)
            vceqq_u8(text_u8x16, vdupq_n_u8(0xB2)), is_after_e1_u8x16);
        danger_u8x16 = vorrq_u8( // Asomtavruli (E1 82 A0-E5)
            danger_u8x16, vandq_u8(vandq_u8(vceqq_u8(text_u8x16, vdupq_n_u8(0x82)), is_after_e1_u8x16),
                                   sz_utf8_uncased_neon_in_byte_range_u8x16_(next_u8x16, 0xA0, 0x46)));
        danger_u8x16 = vorrq_u8( // Nuskhuri (E2 B4)
            danger_u8x16, vandq_u8(vceqq_u8(text_u8x16, vdupq_n_u8(0xB4)), vceqq_u8(previous_u8x16, vdupq_n_u8(0xE2))));
        any_danger_u8x16 = vorrq_u8(any_danger_u8x16, danger_u8x16);
    }
    return vmaxvq_u8(any_danger_u8x16);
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

static const uint8_t index_fold_ascii_alarm_first[2][16] = {
    /* high half: C, E */
    {0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0x47, 0, 0x38, 0},
    /* low half: E1, E2, C3, C4, C5, C7, EF */
    {0, 0x08, 0x10, 0x01, 0x02, 0x44, 0, 0x02, 0, 0, 0, 0, 0, 0, 0, 0x20},
};
static const uint8_t index_fold_ascii_alarm_second[2][16] = {
    /* high half: 84 89, 9F, AC, B0 BA BF */
    {0, 0, 0, 0, 0, 0, 0, 0, 0x14, 0x01, 0x20, 0x4A, 0, 0, 0, 0},
    /* low half: B0, 84, 89, BA, AC, 9F BF */
    {0x02, 0, 0, 0, 0x10, 0, 0, 0, 0, 0x04, 0x08, 0, 0x20, 0, 0, 0x41},
};
static const uint8_t index_fold_ascii_alarm_third[2][16] = {
    /* high half: 80-86, 96-9E, AA */
    {0x47, 0x47, 0x47, 0x47, 0x47, 0x47, 0x47, 0x47, 0x67, 0x4F, 0x57, 0x47, 0x47, 0x47, 0x47, 0x47},
    /* low half: 0 to 6 of 80-86, 6 to E of 96-9E, A of AA */
    {0x67, 0x67, 0x67, 0x67, 0x67, 0x67, 0x6F, 0x4F, 0x4F, 0x4F, 0x5F, 0x4F, 0x4F, 0x4F, 0x4F, 0x47},
};

/* The bits the two halves of each byte have in common */
SZ_HELPER_INLINE uint8x16_t index_fold_ascii_alarm_bits_(uint8x16_t bytes, const uint8_t tables[2][16]) {
    return vandq_u8(vqtbl1q_u8(vld1q_u8(tables[0]), vshrq_n_u8(bytes, 4)),
                    vqtbl1q_u8(vld1q_u8(tables[1]), vandq_u8(bytes, vdupq_n_u8(0x0F))));
}

SZ_HELPER_INLINE sz_u32_t index_fold_ascii_alarm_neon_(uint8x16x2_t text, sz_u32_t alarms) {
    /* None of the characters is ASCII, and most chunks of a text in the Latin alphabet are */
    if (vmaxvq_u8(vorrq_u8(text.val[0], text.val[1])) < 0x80)
        return 0;

    /* Nor has a text in most other alphabets the first byte of one that counts */
    const uint8x16_t counted = vdupq_n_u8((uint8_t)alarms);
    uint8x16x2_t first;
    for (sz_size_t register_index = 0; register_index != 2; ++register_index)
        first.val[register_index] = vandq_u8(
            index_fold_ascii_alarm_bits_(text.val[register_index], index_fold_ascii_alarm_first), counted);
    if (vmaxvq_u8(vorrq_u8(first.val[0], first.val[1])) == 0)
        return 0;

    /* The bits a byte has in common with the one in front of it and the one behind it */
    const uint8x16x2_t previous = sz_utf8_uncased_neon_previous_bytes_u8x16x2_(first);
    const uint8x16x2_t next = sz_utf8_uncased_neon_next_bytes_u8x16x2_(text);
    uint8x16_t danger = vdupq_n_u8(0);
    for (sz_size_t register_index = 0; register_index != 2; ++register_index) {
        uint8x16_t bits = vandq_u8(
            previous.val[register_index],
            index_fold_ascii_alarm_bits_(text.val[register_index], index_fold_ascii_alarm_second));
        bits = vandq_u8(bits, index_fold_ascii_alarm_bits_(next.val[register_index], index_fold_ascii_alarm_third));
        danger = vorrq_u8(danger, bits);
    }
    return vmaxvq_u8(danger);
}

/* The scan loop, and the kernels made of it. */

typedef uint8x16x2_t (*index_fold_fold_t)(uint8x16x2_t text);
typedef sz_u32_t (*index_fold_alarm_t)(uint8x16x2_t text, sz_u32_t full_fold);

static const uint8_t index_fold_lanes[32] = {0,  1,  2,  3,  4,  5,  6,  7,  8,  9,  10, 11, 12, 13, 14, 15,
                                             16, 17, 18, 19, 20, 21, 22, 23, 24, 25, 26, 27, 28, 29, 30, 31};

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
SZ_HELPER_INLINE int64_t index_fold_scan_neon_(index_fold_fold_t fold, index_fold_alarm_t alarm,
                                               const unsigned char *haystack, int64_t haystack_len,
                                               const void *needle_window)
{
    const index_fold_window_t *needle = (const index_fold_window_t *)needle_window;
    const int64_t window_length = needle->folded_length;
    const int64_t step = 33 - window_length - (alarm ? 2 : 0);
    const sz_u32_t step_mask = sz_utf8_uncased_neon_mask_until_((sz_size_t)step);
    const sz_u32_t alarms = needle->alarms;

    const uint8x16_t lanes_low = vld1q_u8(index_fold_lanes);
    const uint8x16_t lanes_high = vld1q_u8(index_fold_lanes + 16);

    /* The four bytes of the window a position has to have to be a candidate */
    const uint8x16_t probe_first = vdupq_n_u8(needle->folded[0]);
    const uint8x16_t probe_second = vdupq_n_u8(needle->folded[needle->probe_second]);
    const uint8x16_t probe_third = vdupq_n_u8(needle->folded[needle->probe_third]);
    const uint8x16_t probe_last = vdupq_n_u8(needle->folded[window_length - 1]);

    /* Where the folded chunk has them, seen from the position: lanes past the chunk come out as zero */
    const uint8x16_t offset_second = vdupq_n_u8(needle->probe_second);
    const uint8x16_t offset_third = vdupq_n_u8(needle->probe_third);
    const uint8x16_t offset_last = vdupq_n_u8((uint8_t)(window_length - 1));

    const uint8x16_t window = vld1q_u8(needle->folded);
    const uint8x16_t window_keep = vcltq_u8(lanes_low, vdupq_n_u8((uint8_t)window_length));

    int64_t position = 0;
    for (; position + 32 <= haystack_len; position += step) {
        const uint8x16x2_t text = vld1q_u8_x2(haystack + position);

        if (alarm && alarm(text, alarms))
            return (position << 2) | INDEX_FOLD_SCAN_DANGER;

        const uint8x16x2_t folded = fold(text);

        uint8x16_t low = vceqq_u8(folded.val[0], probe_first);
        uint8x16_t high = vceqq_u8(folded.val[1], probe_first);
        low = vandq_u8(low, vceqq_u8(vqtbl2q_u8(folded, vaddq_u8(lanes_low, offset_second)), probe_second));
        high = vandq_u8(high, vceqq_u8(vqtbl2q_u8(folded, vaddq_u8(lanes_high, offset_second)), probe_second));
        low = vandq_u8(low, vceqq_u8(vqtbl2q_u8(folded, vaddq_u8(lanes_low, offset_third)), probe_third));
        high = vandq_u8(high, vceqq_u8(vqtbl2q_u8(folded, vaddq_u8(lanes_high, offset_third)), probe_third));
        low = vandq_u8(low, vceqq_u8(vqtbl2q_u8(folded, vaddq_u8(lanes_low, offset_last)), probe_last));
        high = vandq_u8(high, vceqq_u8(vqtbl2q_u8(folded, vaddq_u8(lanes_high, offset_last)), probe_last));

        if (vmaxvq_u32(vreinterpretq_u32_u8(vorrq_u8(low, high))) == 0)
            continue;

        sz_u32_t candidates = sz_utf8_uncased_neon_movemask_u8x16x2_(low, high) & step_mask;
        for (; candidates; candidates &= candidates - 1) {
            const int64_t offset = __builtin_ctz(candidates);

            /*
             * The bytes of the window, folded by themselves: with nothing in
             * front of them and nothing behind them, so that a character the
             * window ends in the middle of does not fold as a whole one.
             */
            uint8x16x2_t alone;
            alone.val[0] = vandq_u8(vqtbl2q_u8(text, vaddq_u8(lanes_low, vdupq_n_u8((uint8_t)offset))), window_keep);
            alone.val[1] = vdupq_n_u8(0);
            const uint8x16_t same = vceqq_u8(fold(alone).val[0], window);

            /* All ones where the lanes of the window are the same */
            if (vminvq_u8(vornq_u8(same, window_keep)) == 0xFF)
                return ((position + offset) << 2) | INDEX_FOLD_SCAN_CANDIDATE;
        }
    }

    return (position << 2) | INDEX_FOLD_SCAN_END;
}

// gocc: scanASCIINeon(haystack []byte, needle *needleWindow) int
// gocc-variant: scanASCIINeonString(haystack string, needle *needleWindow) int
int64_t index_fold_scan_ascii_neon(const unsigned char *haystack, int64_t haystack_len,
                                   const void *needle)
{
    return index_fold_scan_neon_(sz_utf8_uncased_search_neon_ascii_fold_u8x16x2_, (index_fold_alarm_t)0,
                                 haystack, haystack_len, needle);
}

/* For a window of ASCII characters that a character with more bytes can fold to a part of */
// gocc: scanASCIIAlarmNeon(haystack []byte, needle *needleWindow) int
// gocc-variant: scanASCIIAlarmNeonString(haystack string, needle *needleWindow) int
int64_t index_fold_scan_ascii_alarm_neon(const unsigned char *haystack, int64_t haystack_len,
                                         const void *needle)
{
    return index_fold_scan_neon_(sz_utf8_uncased_search_neon_ascii_fold_u8x16x2_, index_fold_ascii_alarm_neon_,
                                 haystack, haystack_len, needle);
}

// gocc: scanWesternEuropeNeon(haystack []byte, needle *needleWindow) int
// gocc-variant: scanWesternEuropeNeonString(haystack string, needle *needleWindow) int
int64_t index_fold_scan_western_europe_neon(const unsigned char *haystack, int64_t haystack_len,
                                            const void *needle)
{
    return index_fold_scan_neon_(sz_utf8_uncased_search_neon_western_europe_fold_u8x16x2_,
                                 sz_utf8_uncased_search_neon_western_europe_alarm_u8x16x2_,
                                 haystack, haystack_len, needle);
}

// gocc: scanCentralEuropeNeon(haystack []byte, needle *needleWindow) int
// gocc-variant: scanCentralEuropeNeonString(haystack string, needle *needleWindow) int
int64_t index_fold_scan_central_europe_neon(const unsigned char *haystack, int64_t haystack_len,
                                            const void *needle)
{
    return index_fold_scan_neon_(sz_utf8_uncased_search_neon_central_europe_fold_u8x16x2_,
                                 sz_utf8_uncased_search_neon_central_europe_alarm_u8x16x2_,
                                 haystack, haystack_len, needle);
}

// gocc: scanCyrillicNeon(haystack []byte, needle *needleWindow) int
// gocc-variant: scanCyrillicNeonString(haystack string, needle *needleWindow) int
int64_t index_fold_scan_cyrillic_neon(const unsigned char *haystack, int64_t haystack_len,
                                      const void *needle)
{
    return index_fold_scan_neon_(sz_utf8_uncased_search_neon_cyrillic_fold_u8x16x2_,
                                 sz_utf8_uncased_search_neon_cyrillic_alarm_u8x16x2_,
                                 haystack, haystack_len, needle);
}

// gocc: scanGreekNeon(haystack []byte, needle *needleWindow) int
// gocc-variant: scanGreekNeonString(haystack string, needle *needleWindow) int
int64_t index_fold_scan_greek_neon(const unsigned char *haystack, int64_t haystack_len,
                                   const void *needle)
{
    return index_fold_scan_neon_(sz_utf8_uncased_search_neon_greek_fold_u8x16x2_,
                                 sz_utf8_uncased_search_neon_greek_alarm_u8x16x2_,
                                 haystack, haystack_len, needle);
}

// gocc: scanArmenianNeon(haystack []byte, needle *needleWindow) int
// gocc-variant: scanArmenianNeonString(haystack string, needle *needleWindow) int
int64_t index_fold_scan_armenian_neon(const unsigned char *haystack, int64_t haystack_len,
                                      const void *needle)
{
    return index_fold_scan_neon_(sz_utf8_uncased_search_neon_armenian_fold_u8x16x2_,
                                 sz_utf8_uncased_search_neon_armenian_alarm_u8x16x2_,
                                 haystack, haystack_len, needle);
}

// gocc: scanVietnameseNeon(haystack []byte, needle *needleWindow) int
// gocc-variant: scanVietnameseNeonString(haystack string, needle *needleWindow) int
int64_t index_fold_scan_vietnamese_neon(const unsigned char *haystack, int64_t haystack_len,
                                        const void *needle)
{
    return index_fold_scan_neon_(sz_utf8_uncased_search_neon_vietnamese_fold_u8x16x2_,
                                 sz_utf8_uncased_search_neon_vietnamese_alarm_u8x16x2_,
                                 haystack, haystack_len, needle);
}

/* Georgian has no case to fold in its own letters, it is the ASCII around them that is folded */
// gocc: scanGeorgianNeon(haystack []byte, needle *needleWindow) int
// gocc-variant: scanGeorgianNeonString(haystack string, needle *needleWindow) int
int64_t index_fold_scan_georgian_neon(const unsigned char *haystack, int64_t haystack_len,
                                      const void *needle)
{
    return index_fold_scan_neon_(sz_utf8_uncased_search_neon_ascii_fold_u8x16x2_,
                                 sz_utf8_uncased_search_neon_georgian_alarm_u8x16x2_,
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
// gocc: scanCaselessNeon(haystack []byte, probes *needleProbes) int
// gocc-variant: scanCaselessNeonString(haystack string, probes *needleProbes) int
int64_t index_fold_scan_caseless_neon(const unsigned char *haystack, int64_t haystack_len,
                                      const void *needle_probes)
{
    const index_fold_probes_t *probes = (const index_fold_probes_t *)needle_probes;
    const int64_t reach = probes->reach;

    const unsigned char *first_at = haystack + probes->offsets[0];
    const unsigned char *second_at = haystack + probes->offsets[1];
    const unsigned char *third_at = haystack + probes->offsets[2];

    const uint8x16_t first = vdupq_n_u8(probes->bytes[0]);
    const uint8x16_t second = vdupq_n_u8(probes->bytes[1]);
    const uint8x16_t third = vdupq_n_u8(probes->bytes[2]);

    /* Where the last step is */
    const int64_t last = haystack_len - reach - 64;
    if (last < 0)
        return INDEX_FOLD_SCAN_END;

    for (int64_t position = 0;; position = position + 64 < last ? position + 64 : last) {
        uint8x16_t found[4];
        for (sz_size_t register_index = 0; register_index != 4; ++register_index) {
            const int64_t at = position + 16 * (int64_t)register_index;
            found[register_index] = vandq_u8(
                vandq_u8(vceqq_u8(vld1q_u8(first_at + at), first), vceqq_u8(vld1q_u8(second_at + at), second)),
                vceqq_u8(vld1q_u8(third_at + at), third));
        }

        const uint8x16_t any = vorrq_u8(vorrq_u8(found[0], found[1]), vorrq_u8(found[2], found[3]));
        if (vmaxvq_u32(vreinterpretq_u32_u8(any)) == 0) {
            if (position == last)
                break;
            continue;
        }

        const uint64_t candidates = (uint64_t)sz_utf8_uncased_neon_movemask_u8x16x2_(found[0], found[1]) |
                                    (uint64_t)sz_utf8_uncased_neon_movemask_u8x16x2_(found[2], found[3]) << 32;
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
 * for a needle without a case.
 */
// gocc: scanProbesNeon(haystack []byte, probes *maskedProbes) int
// gocc-variant: scanProbesNeonString(haystack string, probes *maskedProbes) int
int64_t index_fold_scan_probes_neon(const unsigned char *haystack, int64_t haystack_len,
                                    const void *masked_probes)
{
    const index_fold_masked_probes_t *probes = (const index_fold_masked_probes_t *)masked_probes;
    const int64_t reach = probes->reach;

    const unsigned char *first_at = haystack + probes->offsets[0];
    const unsigned char *second_at = haystack + probes->offsets[1];
    const unsigned char *third_at = haystack + probes->offsets[2];

    const uint8x16_t first = vdupq_n_u8(probes->bytes[0]);
    const uint8x16_t second = vdupq_n_u8(probes->bytes[1]);
    const uint8x16_t third = vdupq_n_u8(probes->bytes[2]);

    const uint8x16_t first_mask = vdupq_n_u8(probes->masks[0]);
    const uint8x16_t second_mask = vdupq_n_u8(probes->masks[1]);
    const uint8x16_t third_mask = vdupq_n_u8(probes->masks[2]);

    /* Where the last step is */
    const int64_t last = haystack_len - reach - 64;
    if (last < 0)
        return INDEX_FOLD_SCAN_END;

    for (int64_t position = 0;; position = position + 64 < last ? position + 64 : last) {
        uint8x16_t found[4];
        for (sz_size_t register_index = 0; register_index != 4; ++register_index) {
            const int64_t at = position + 16 * (int64_t)register_index;
            found[register_index] = vandq_u8(
                vandq_u8(vceqq_u8(vandq_u8(vld1q_u8(first_at + at), first_mask), first),
                         vceqq_u8(vandq_u8(vld1q_u8(second_at + at), second_mask), second)),
                vceqq_u8(vandq_u8(vld1q_u8(third_at + at), third_mask), third));
        }

        const uint8x16_t any = vorrq_u8(vorrq_u8(found[0], found[1]), vorrq_u8(found[2], found[3]));
        if (vmaxvq_u32(vreinterpretq_u32_u8(any)) == 0) {
            if (position == last)
                break;
            continue;
        }

        const uint64_t candidates = (uint64_t)sz_utf8_uncased_neon_movemask_u8x16x2_(found[0], found[1]) |
                                    (uint64_t)sz_utf8_uncased_neon_movemask_u8x16x2_(found[2], found[3]) << 32;
        return ((position + __builtin_ctzll(candidates)) << 2) | INDEX_FOLD_SCAN_CANDIDATE;
    }

    return ((haystack_len - reach) << 2) | INDEX_FOLD_SCAN_END;
}
