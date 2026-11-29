//go:build ignore

/*
 * Unicode simple-case-folded substring search for AArch64.
 *
 * Unlike full case folding, every input rune produces exactly one output
 * rune. That lets the Unicode path use a conventional rolling window: no
 * expansion buffers, reverse iterators, mid-expansion candidates, or folded
 * byte-length metadata are needed. ASCII strings use a 16-lane NEON search.
 */

#include <arm_neon.h>
#include <stddef.h>
#include <stdint.h>

#include "index_fold_simple_table.inc"

#define SIMPLE_FOLD_ALWAYS_INLINE static inline __attribute__((always_inline))
#define SIMPLE_FOLD_NOINLINE static __attribute__((noinline))
#define SIMPLE_FOLD_RING_CAPACITY 32u
#define SIMPLE_FOLD_MALFORMED_TAG 0x80000000u

typedef enum {
    SIMPLE_FOLD_PROFILE_NONE = 0,
    SIMPLE_FOLD_PROFILE_ASCII,
    SIMPLE_FOLD_PROFILE_WESTERN,
    SIMPLE_FOLD_PROFILE_CENTRAL,
    SIMPLE_FOLD_PROFILE_CYRILLIC,
    SIMPLE_FOLD_PROFILE_GREEK,
    SIMPLE_FOLD_PROFILE_ARMENIAN,
    SIMPLE_FOLD_PROFILE_VIETNAMESE,
    SIMPLE_FOLD_PROFILE_GEORGIAN,
} simple_fold_profile;

typedef struct {
    uint8_t bytes[16];
    uint8_t length;
    uint8_t probe_second;
    uint8_t probe_third;
    simple_fold_profile profile;
} simple_fold_needle;

SIMPLE_FOLD_ALWAYS_INLINE uint8x16_t simple_fold_ascii_u8x16(uint8x16_t value) {
    uint8x16_t const upper = vandq_u8(vcgeq_u8(value, vdupq_n_u8('A')), vcleq_u8(value, vdupq_n_u8('Z')));
    return vaddq_u8(value, vandq_u8(upper, vdupq_n_u8(0x20)));
}

SIMPLE_FOLD_ALWAYS_INLINE uint8x16x2_t simple_fold_ascii_u8x16x2(uint8x16x2_t value) {
    value.val[0] = simple_fold_ascii_u8x16(value.val[0]);
    value.val[1] = simple_fold_ascii_u8x16(value.val[1]);
    return value;
}

SIMPLE_FOLD_ALWAYS_INLINE uint8x16_t simple_fold_byte_range(uint8x16_t values, uint8_t first,
                                                            uint8_t length) {
    return vcltq_u8(vsubq_u8(values, vdupq_n_u8(first)), vdupq_n_u8(length));
}

SIMPLE_FOLD_ALWAYS_INLINE uint8x16x2_t simple_fold_previous_bytes(uint8x16x2_t source) {
    uint8x16_t const zero = vdupq_n_u8(0);
    uint8x16x2_t result;
    result.val[0] = vextq_u8(zero, source.val[0], 15);
    result.val[1] = vextq_u8(source.val[0], source.val[1], 15);
    return result;
}

SIMPLE_FOLD_ALWAYS_INLINE uint8x16x2_t simple_fold_next_bytes(uint8x16x2_t source) {
    uint8x16_t const zero = vdupq_n_u8(0);
    uint8x16x2_t result;
    result.val[0] = vextq_u8(source.val[0], source.val[1], 1);
    result.val[1] = vextq_u8(source.val[1], zero, 1);
    return result;
}

SIMPLE_FOLD_ALWAYS_INLINE uint32_t simple_fold_movemask(uint8x16_t low, uint8x16_t high) {
    static uint8_t const weights[16] = {1, 2, 4, 8, 16, 32, 64, 128, 1, 2, 4, 8, 16, 32, 64, 128};
    uint8x16_t const bits = vld1q_u8(weights);
    low = vandq_u8(low, bits);
    high = vandq_u8(high, bits);
    uint32_t const low_mask = (uint32_t)vaddv_u8(vget_low_u8(low)) |
                              ((uint32_t)vaddv_u8(vget_high_u8(low)) << 8);
    uint32_t const high_mask = (uint32_t)vaddv_u8(vget_low_u8(high)) |
                               ((uint32_t)vaddv_u8(vget_high_u8(high)) << 8);
    return low_mask | (high_mask << 16);
}

SIMPLE_FOLD_ALWAYS_INLINE uint32_t simple_fold_mask_until(size_t count) {
    return count >= 32 ? UINT32_MAX : ((uint32_t)1 << count) - 1;
}

SIMPLE_FOLD_NOINLINE uint8x16x2_t simple_fold_load_padded(unsigned char const *source, size_t length) {
    uint8_t buffer[32] = {0};
    for (size_t index = 0; index != length; ++index) buffer[index] = source[index];
    return vld1q_u8_x2(buffer);
}

SIMPLE_FOLD_ALWAYS_INLINE uint8_t simple_fold_ascii_byte(uint8_t value) {
    return value + ((uint8_t)(value - 'A') <= ('Z' - 'A') ? 0x20 : 0);
}

SIMPLE_FOLD_ALWAYS_INLINE int simple_fold_is_ascii(unsigned char const *text, size_t length) {
    while (length >= 16) {
        if ((vmaxvq_u32(vreinterpretq_u32_u8(vld1q_u8(text))) & 0x80808080u) != 0) return 0;
        text += 16;
        length -= 16;
    }
    while (length != 0) {
        if ((*text & 0x80u) != 0) return 0;
        ++text;
        --length;
    }
    return 1;
}

SIMPLE_FOLD_ALWAYS_INLINE int simple_fold_ascii_equal(unsigned char const *a, unsigned char const *b,
                                                        size_t length) {
    while (length >= 16) {
        uint8x16_t const left = simple_fold_ascii_u8x16(vld1q_u8(a));
        uint8x16_t const right = simple_fold_ascii_u8x16(vld1q_u8(b));
        if (vminvq_u8(vceqq_u8(left, right)) == 0) return 0;
        a += 16;
        b += 16;
        length -= 16;
    }
    while (length != 0) {
        if (simple_fold_ascii_byte(*a) != simple_fold_ascii_byte(*b)) return 0;
        ++a;
        ++b;
        --length;
    }
    return 1;
}

SIMPLE_FOLD_ALWAYS_INLINE int64_t simple_fold_ascii_index(unsigned char const *haystack, size_t haystack_length,
                                                           unsigned char const *needle, size_t needle_length) {
    if (needle_length > haystack_length) return -1;

    size_t const candidate_count = haystack_length - needle_length + 1;
    size_t const last = needle_length - 1;
    uint8x16_t const first_probe = vdupq_n_u8(simple_fold_ascii_byte(needle[0]));
    uint8x16_t const last_probe = vdupq_n_u8(simple_fold_ascii_byte(needle[last]));
    size_t offset = 0;

    while (offset + 16 <= candidate_count) {
        uint8x16_t const first_values = simple_fold_ascii_u8x16(vld1q_u8(haystack + offset));
        uint8x16_t const last_values = simple_fold_ascii_u8x16(vld1q_u8(haystack + offset + last));
        uint8x16_t const candidates = vandq_u8(vceqq_u8(first_values, first_probe),
                                               vceqq_u8(last_values, last_probe));
        if (vmaxvq_u8(candidates) != 0) {
            uint8_t lanes[16];
            vst1q_u8(lanes, candidates);
            for (size_t lane = 0; lane != 16; ++lane) {
                if (lanes[lane] != 0 &&
                    simple_fold_ascii_equal(haystack + offset + lane, needle, needle_length))
                    return (int64_t)(offset + lane);
            }
        }
        offset += 16;
    }

    for (; offset != candidate_count; ++offset) {
        if (simple_fold_ascii_byte(haystack[offset]) == simple_fold_ascii_byte(needle[0]) &&
            simple_fold_ascii_byte(haystack[offset + last]) == simple_fold_ascii_byte(needle[last]) &&
            simple_fold_ascii_equal(haystack + offset, needle, needle_length))
            return (int64_t)offset;
    }
    return -1;
}

SIMPLE_FOLD_NOINLINE uint32_t simple_fold_rune_uncommon(uint32_t rune) {
    size_t low = 0;
    size_t high = sizeof(simple_fold_sources) / sizeof(simple_fold_sources[0]);
    while (low < high) {
        size_t const middle = low + (high - low) / 2;
        uint32_t const source = simple_fold_sources[middle];
        if (source < rune)
            low = middle + 1;
        else
            high = middle;
    }
    if (low != sizeof(simple_fold_sources) / sizeof(simple_fold_sources[0]) && simple_fold_sources[low] == rune)
        return simple_fold_targets[low];
    return rune;
}

SIMPLE_FOLD_ALWAYS_INLINE uint32_t simple_fold_rune(uint32_t rune) {
    if (rune <= 0x7Fu) return simple_fold_ascii_byte((uint8_t)rune);

    /* Hot script ranges avoid both a table search and a helper call. */
    if ((uint32_t)(rune - 0x00C0u) <= 0x16u || (uint32_t)(rune - 0x00D8u) <= 0x06u) return rune + 0x20u;
    if ((uint32_t)(rune - 0x00DFu) <= 0x17u || (uint32_t)(rune - 0x00F8u) <= 0x06u) return rune;
    if ((uint32_t)(rune - 0x0391u) <= 0x10u || (uint32_t)(rune - 0x03A3u) <= 0x08u) return rune + 0x20u;
    if (rune == 0x03C2u) return 0x03C3u;
    if ((uint32_t)(rune - 0x03B1u) <= 0x18u) return rune;
    if ((uint32_t)(rune - 0x0410u) <= 0x1Fu) return rune + 0x20u;
    if ((uint32_t)(rune - 0x0400u) <= 0x0Fu) return rune + 0x50u;
    if ((uint32_t)(rune - 0x0430u) <= 0x1Fu || (uint32_t)(rune - 0x0450u) <= 0x0Fu) return rune;
    if ((uint32_t)(rune - 0x0531u) <= 0x25u) return rune + 0x30u;
    if ((uint32_t)(rune - 0x0561u) <= 0x26u) return rune;
    return simple_fold_rune_uncommon(rune);
}

SIMPLE_FOLD_ALWAYS_INLINE int simple_fold_is_continuation(uint8_t value) {
    return (value & 0xC0u) == 0x80u;
}

SIMPLE_FOLD_ALWAYS_INLINE size_t simple_fold_encode(uint32_t rune, uint8_t *destination) {
    if (rune <= 0x7Fu) {
        destination[0] = (uint8_t)rune;
        return 1;
    }
    if (rune <= 0x7FFu) {
        destination[0] = (uint8_t)(0xC0u | (rune >> 6));
        destination[1] = (uint8_t)(0x80u | (rune & 0x3Fu));
        return 2;
    }
    if (rune <= 0xFFFFu) {
        destination[0] = (uint8_t)(0xE0u | (rune >> 12));
        destination[1] = (uint8_t)(0x80u | ((rune >> 6) & 0x3Fu));
        destination[2] = (uint8_t)(0x80u | (rune & 0x3Fu));
        return 3;
    }
    destination[0] = (uint8_t)(0xF0u | (rune >> 18));
    destination[1] = (uint8_t)(0x80u | ((rune >> 12) & 0x3Fu));
    destination[2] = (uint8_t)(0x80u | ((rune >> 6) & 0x3Fu));
    destination[3] = (uint8_t)(0x80u | (rune & 0x3Fu));
    return 4;
}

/* Returns zero for malformed input. Callers consume one tagged byte then. */
SIMPLE_FOLD_ALWAYS_INLINE size_t simple_fold_decode(unsigned char const *text, unsigned char const *end,
                                                     uint32_t *rune) {
    uint8_t const first = text[0];
    if (first < 0x80u) {
        *rune = first;
        return 1;
    }
    if (first >= 0xC2u && first <= 0xDFu && end - text >= 2 && simple_fold_is_continuation(text[1])) {
        *rune = ((uint32_t)(first & 0x1Fu) << 6) | (uint32_t)(text[1] & 0x3Fu);
        return 2;
    }
    if (first >= 0xE0u && first <= 0xEFu && end - text >= 3 && simple_fold_is_continuation(text[2])) {
        uint8_t const second = text[1];
        int const second_ok = (first == 0xE0u) ? second >= 0xA0u && second <= 0xBFu
                              : (first == 0xEDu) ? second >= 0x80u && second <= 0x9Fu
                                                : simple_fold_is_continuation(second);
        if (second_ok) {
            *rune = ((uint32_t)(first & 0x0Fu) << 12) | ((uint32_t)(second & 0x3Fu) << 6) |
                    (uint32_t)(text[2] & 0x3Fu);
            return 3;
        }
    }
    if (first >= 0xF0u && first <= 0xF4u && end - text >= 4 && simple_fold_is_continuation(text[2]) &&
        simple_fold_is_continuation(text[3])) {
        uint8_t const second = text[1];
        int const second_ok = (first == 0xF0u) ? second >= 0x90u && second <= 0xBFu
                              : (first == 0xF4u) ? second >= 0x80u && second <= 0x8Fu
                                                : simple_fold_is_continuation(second);
        if (second_ok) {
            *rune = ((uint32_t)(first & 0x07u) << 18) | ((uint32_t)(second & 0x3Fu) << 12) |
                    ((uint32_t)(text[2] & 0x3Fu) << 6) | (uint32_t)(text[3] & 0x3Fu);
            return 4;
        }
    }
    return 0;
}

SIMPLE_FOLD_ALWAYS_INLINE simple_fold_profile simple_fold_rune_profile(uint32_t rune) {
    if (rune <= 0x7Fu) return SIMPLE_FOLD_PROFILE_ASCII;
    if (rune <= 0x00FFu) return SIMPLE_FOLD_PROFILE_WESTERN;
    if (rune <= 0x017Fu) return SIMPLE_FOLD_PROFILE_CENTRAL;
    if ((uint32_t)(rune - 0x0400u) <= 0x5Fu) return SIMPLE_FOLD_PROFILE_CYRILLIC;
    if ((uint32_t)(rune - 0x0370u) <= 0x8Fu) return SIMPLE_FOLD_PROFILE_GREEK;
    if ((uint32_t)(rune - 0x0530u) <= 0x5Fu) return SIMPLE_FOLD_PROFILE_ARMENIAN;
    if (rune == 0x01A0u || rune == 0x01A1u || rune == 0x01AFu || rune == 0x01B0u ||
        (uint32_t)(rune - 0x1E00u) <= 0xFFu)
        return SIMPLE_FOLD_PROFILE_VIETNAMESE;
    if ((uint32_t)(rune - 0x10A0u) <= 0x5Fu || (uint32_t)(rune - 0x1C90u) <= 0x2Fu)
        return SIMPLE_FOLD_PROFILE_GEORGIAN;
    return SIMPLE_FOLD_PROFILE_NONE;
}

SIMPLE_FOLD_ALWAYS_INLINE simple_fold_profile simple_fold_merge_profile(simple_fold_profile current,
                                                                         simple_fold_profile next) {
    if (next == SIMPLE_FOLD_PROFILE_ASCII) return current;
    if (current == SIMPLE_FOLD_PROFILE_ASCII) return next;
    if (current == next) return current;
    if ((current == SIMPLE_FOLD_PROFILE_WESTERN && next == SIMPLE_FOLD_PROFILE_CENTRAL) ||
        (current == SIMPLE_FOLD_PROFILE_CENTRAL && next == SIMPLE_FOLD_PROFILE_WESTERN))
        return SIMPLE_FOLD_PROFILE_CENTRAL;
    if ((current == SIMPLE_FOLD_PROFILE_VIETNAMESE &&
         (next == SIMPLE_FOLD_PROFILE_WESTERN || next == SIMPLE_FOLD_PROFILE_CENTRAL)) ||
        (next == SIMPLE_FOLD_PROFILE_VIETNAMESE &&
         (current == SIMPLE_FOLD_PROFILE_WESTERN || current == SIMPLE_FOLD_PROFILE_CENTRAL)))
        return SIMPLE_FOLD_PROFILE_VIETNAMESE;
    return SIMPLE_FOLD_PROFILE_NONE;
}

SIMPLE_FOLD_ALWAYS_INLINE int simple_fold_analyze_needle(unsigned char const *needle, size_t needle_length,
                                                          simple_fold_needle *metadata) {
    unsigned char const *cursor = needle;
    unsigned char const *end = needle + needle_length;
    simple_fold_profile profile = SIMPLE_FOLD_PROFILE_ASCII;
    size_t folded_length = 0;

    while (cursor != end) {
        uint32_t source;
        size_t const source_length = simple_fold_decode(cursor, end, &source);
        if (source_length == 0) return 0;
        uint32_t const folded = simple_fold_rune(source);
        simple_fold_profile source_profile = simple_fold_rune_profile(source);
        simple_fold_profile folded_profile = simple_fold_rune_profile(folded);
        if (source_profile == SIMPLE_FOLD_PROFILE_NONE || folded_profile == SIMPLE_FOLD_PROFILE_NONE) return 0;
        profile = simple_fold_merge_profile(profile, source_profile);
        profile = simple_fold_merge_profile(profile, folded_profile);
        if (profile == SIMPLE_FOLD_PROFILE_NONE) return 0;
        uint8_t encoded[4];
        size_t const encoded_length = simple_fold_encode(folded, encoded);
        /* Fixed-position byte kernels require each simple mapping to preserve UTF-8 width. */
        if (encoded_length != source_length) return 0;
        if (folded_length + encoded_length > sizeof(metadata->bytes)) return 0;
        for (size_t index = 0; index != encoded_length; ++index)
            metadata->bytes[folded_length + index] = encoded[index];
        folded_length += encoded_length;
        cursor += source_length;
    }
    if (folded_length == 0 || folded_length > sizeof(metadata->bytes)) return 0;
    metadata->length = (uint8_t)folded_length;
    metadata->profile = profile;
    metadata->probe_second = (uint8_t)(folded_length / 3);
    metadata->probe_third = (uint8_t)((folded_length * 2) / 3);
    if (metadata->probe_second == 0 && folded_length > 1) metadata->probe_second = 1;
    if (metadata->probe_third >= folded_length) metadata->probe_third = (uint8_t)(folded_length - 1);
    return 1;
}

typedef struct {
    unsigned char const *cursor;
    unsigned char const *end;
} simple_fold_iterator;

SIMPLE_FOLD_ALWAYS_INLINE int simple_fold_next(simple_fold_iterator *iterator, uint32_t *folded,
                                                unsigned char const **source) {
    if (iterator->cursor == iterator->end) return 0;
    *source = iterator->cursor;
    uint32_t rune;
    size_t length = simple_fold_decode(iterator->cursor, iterator->end, &rune);
    if (length == 0) {
        *folded = SIMPLE_FOLD_MALFORMED_TAG | (uint32_t)*iterator->cursor;
        length = 1;
    } else {
        *folded = simple_fold_rune(rune);
    }
    iterator->cursor += length;
    return 1;
}

SIMPLE_FOLD_ALWAYS_INLINE int simple_fold_window_equal(uint32_t const *window, size_t head,
                                                        uint32_t const *needle, size_t length) {
    for (size_t index = 0; index != length; ++index) {
        size_t slot = head + index;
        if (slot >= length) slot -= length;
        if (window[slot] != needle[index]) return 0;
    }
    return 1;
}

SIMPLE_FOLD_ALWAYS_INLINE int simple_fold_verify(unsigned char const *haystack, unsigned char const *haystack_end,
                                                  unsigned char const *needle, unsigned char const *needle_end) {
    simple_fold_iterator haystack_iterator = {haystack, haystack_end};
    simple_fold_iterator needle_iterator = {needle, needle_end};
    uint32_t haystack_rune, needle_rune;
    unsigned char const *ignored;
    while (simple_fold_next(&needle_iterator, &needle_rune, &ignored)) {
        if (!simple_fold_next(&haystack_iterator, &haystack_rune, &ignored) || haystack_rune != needle_rune)
            return 0;
    }
    return 1;
}

SIMPLE_FOLD_ALWAYS_INLINE int64_t simple_fold_unicode_index(unsigned char const *haystack, size_t haystack_length,
                                                             unsigned char const *needle, size_t needle_length) {
    unsigned char const *haystack_end = haystack + haystack_length;
    unsigned char const *needle_end = needle + needle_length;
    uint32_t needle_runes[SIMPLE_FOLD_RING_CAPACITY];
    size_t needle_prefix_count = 0;
    size_t needle_total_count = 0;
    uint64_t needle_hash = 0;
    simple_fold_iterator needle_iterator = {needle, needle_end};
    uint32_t rune;
    unsigned char const *source;

    while (needle_prefix_count != SIMPLE_FOLD_RING_CAPACITY && simple_fold_next(&needle_iterator, &rune, &source)) {
        needle_runes[needle_prefix_count++] = rune;
        needle_hash = needle_hash * 257u + rune;
    }
    needle_total_count = needle_prefix_count;
    while (simple_fold_next(&needle_iterator, &rune, &source)) ++needle_total_count;

    if (needle_prefix_count == 1 && needle_total_count == 1) {
        simple_fold_iterator iterator = {haystack, haystack_end};
        while (simple_fold_next(&iterator, &rune, &source))
            if (rune == needle_runes[0]) return (int64_t)(source - haystack);
        return -1;
    }

    uint64_t hash_multiplier = 1;
    for (size_t index = 1; index != needle_prefix_count; ++index) hash_multiplier *= 257u;

    uint32_t window[SIMPLE_FOLD_RING_CAPACITY];
    uint64_t window_hash = 0;
    simple_fold_iterator haystack_iterator = {haystack, haystack_end};
    for (size_t index = 0; index != needle_prefix_count; ++index) {
        if (!simple_fold_next(&haystack_iterator, &window[index], &source)) return -1;
        window_hash = window_hash * 257u + window[index];
    }

    size_t head = 0;
    unsigned char const *window_start = haystack;
    for (;;) {
        if (window_hash == needle_hash && simple_fold_window_equal(window, head, needle_runes, needle_prefix_count)) {
            if (needle_total_count <= SIMPLE_FOLD_RING_CAPACITY ||
                simple_fold_verify(window_start, haystack_end, needle, needle_end))
                return (int64_t)(window_start - haystack);
        }

        uint32_t next;
        unsigned char const *next_source;
        if (!simple_fold_next(&haystack_iterator, &next, &next_source)) return -1;
        window_hash -= (uint64_t)window[head] * hash_multiplier;
        window_hash = window_hash * 257u + next;
        window[head] = next;

        /* One-to-one folding means advancing the window drops exactly one source rune. */
        uint32_t ignored_rune;
        size_t dropped_length = simple_fold_decode(window_start, haystack_end, &ignored_rune);
        window_start += dropped_length == 0 ? 1 : dropped_length;
        if (++head == needle_prefix_count) head = 0;
    }
}

/*
 * Script kernels below only rewrite UTF-8 bytes for simple C/S mappings that
 * preserve byte width. Their alarms cover mappings that cross UTF-8 blocks or
 * widths; those rare inputs are handed to simple_fold_unicode_index.
 */

SIMPLE_FOLD_NOINLINE uint8x16x2_t simple_fold_western_kernel(uint8x16x2_t text) {
    uint8x16x2_t result = simple_fold_ascii_u8x16x2(text);
    uint8x16x2_t previous = simple_fold_previous_bytes(text);
    for (size_t register_index = 0; register_index != 2; ++register_index) {
        uint8x16_t bytes = text.val[register_index];
        uint8x16_t after_c3 = vceqq_u8(previous.val[register_index], vdupq_n_u8(0xC3));
        uint8x16_t upper = vandq_u8(after_c3, simple_fold_byte_range(bytes, 0x80, 0x1F));
        upper = vbicq_u8(upper, vceqq_u8(bytes, vdupq_n_u8(0x97))); /* multiplication sign */
        result.val[register_index] = vaddq_u8(result.val[register_index], vandq_u8(upper, vdupq_n_u8(0x20)));
    }
    return result;
}

SIMPLE_FOLD_NOINLINE uint32_t simple_fold_western_alarm(uint8x16x2_t text) {
    uint8x16x2_t previous = simple_fold_previous_bytes(text);
    uint8x16x2_t next = simple_fold_next_bytes(text);
    uint8x16_t any = vdupq_n_u8(0);
    for (size_t register_index = 0; register_index != 2; ++register_index) {
        uint8x16_t bytes = text.val[register_index];
        uint8x16_t before = previous.val[register_index];
        uint8x16_t after = next.val[register_index];
        uint8x16_t after_c5 = vceqq_u8(before, vdupq_n_u8(0xC5));
        uint8x16_t danger = vandq_u8(after_c5, vorrq_u8(vceqq_u8(bytes, vdupq_n_u8(0xB8)),
                                                        vceqq_u8(bytes, vdupq_n_u8(0xBF))));
        uint8x16_t e1_ba = vandq_u8(vceqq_u8(before, vdupq_n_u8(0xE1)), vceqq_u8(bytes, vdupq_n_u8(0xBA)));
        danger = vorrq_u8(danger, vandq_u8(e1_ba, vceqq_u8(after, vdupq_n_u8(0x9E))));
        uint8x16_t e2_84 = vandq_u8(vceqq_u8(before, vdupq_n_u8(0xE2)), vceqq_u8(bytes, vdupq_n_u8(0x84)));
        danger = vorrq_u8(danger, vandq_u8(e2_84, vorrq_u8(vceqq_u8(after, vdupq_n_u8(0xAA)),
                                                           vceqq_u8(after, vdupq_n_u8(0xAB)))));
        any = vorrq_u8(any, danger);
    }
    return vmaxvq_u8(any);
}

static uint8_t const simple_fold_central_c4_deltas[64] = {
    1,0,1,0,1,0,1,0,1,0,1,0,1,0,1,0, 1,0,1,0,1,0,1,0,1,0,1,0,1,0,1,0,
    1,0,1,0,1,0,1,0,1,0,1,0,1,0,1,0, 0,0,1,0,1,0,1,0,0,1,0,1,0,1,0,0,
};
static uint8_t const simple_fold_central_c5_deltas[64] = {
    0,1,0,1,0,1,0,1,0,0,1,0,1,0,1,0, 1,0,1,0,1,0,1,0,1,0,1,0,1,0,1,0,
    1,0,1,0,1,0,1,0,1,0,1,0,1,0,1,0, 1,0,1,0,1,0,1,0,0,1,0,1,0,1,0,0,
};

SIMPLE_FOLD_NOINLINE uint8x16x2_t simple_fold_central_kernel(uint8x16x2_t text) {
    uint8x16x2_t result = simple_fold_ascii_u8x16x2(text);
    uint8x16x2_t previous = simple_fold_previous_bytes(text);
    uint8x16x4_t c4_lut = vld1q_u8_x4(simple_fold_central_c4_deltas);
    uint8x16x4_t c5_lut = vld1q_u8_x4(simple_fold_central_c5_deltas);
    for (size_t register_index = 0; register_index != 2; ++register_index) {
        uint8x16_t bytes = text.val[register_index];
        uint8x16_t before = previous.val[register_index];
        uint8x16_t after_c3 = vceqq_u8(before, vdupq_n_u8(0xC3));
        uint8x16_t after_c4 = vceqq_u8(before, vdupq_n_u8(0xC4));
        uint8x16_t after_c5 = vceqq_u8(before, vdupq_n_u8(0xC5));
        uint8x16_t upper = vandq_u8(after_c3, simple_fold_byte_range(bytes, 0x80, 0x1F));
        upper = vbicq_u8(upper, vceqq_u8(bytes, vdupq_n_u8(0x97)));
        uint8x16_t index = vandq_u8(bytes, vdupq_n_u8(0x3F));
        uint8x16_t delta = vorrq_u8(vandq_u8(vqtbl4q_u8(c4_lut, index), after_c4),
                                    vandq_u8(vqtbl4q_u8(c5_lut, index), after_c5));
        delta = vandq_u8(delta, simple_fold_byte_range(bytes, 0x80, 0x40));
        delta = vorrq_u8(delta, vandq_u8(upper, vdupq_n_u8(0x20)));
        result.val[register_index] = vaddq_u8(result.val[register_index], delta);
    }
    return result;
}

SIMPLE_FOLD_NOINLINE uint32_t simple_fold_central_alarm(uint8x16x2_t text) {
    uint8x16x2_t previous = simple_fold_previous_bytes(text);
    uint8x16x2_t next = simple_fold_next_bytes(text);
    uint8x16_t any = vdupq_n_u8(0);
    for (size_t register_index = 0; register_index != 2; ++register_index) {
        uint8x16_t bytes = text.val[register_index];
        uint8x16_t before = previous.val[register_index];
        uint8x16_t after = next.val[register_index];
        uint8x16_t danger = vandq_u8(vceqq_u8(before, vdupq_n_u8(0xC4)), vceqq_u8(bytes, vdupq_n_u8(0xBF)));
        danger = vorrq_u8(danger, vandq_u8(vceqq_u8(before, vdupq_n_u8(0xC5)),
                                           vorrq_u8(vceqq_u8(bytes, vdupq_n_u8(0xB8)),
                                                    vceqq_u8(bytes, vdupq_n_u8(0xBF)))));
        uint8x16_t e2_84 = vandq_u8(vceqq_u8(before, vdupq_n_u8(0xE2)), vceqq_u8(bytes, vdupq_n_u8(0x84)));
        danger = vorrq_u8(danger, vandq_u8(e2_84, vceqq_u8(after, vdupq_n_u8(0xAA))));
        any = vorrq_u8(any, danger);
    }
    return vmaxvq_u8(any);
}

SIMPLE_FOLD_NOINLINE uint8x16x2_t simple_fold_cyrillic_kernel(uint8x16x2_t text) {
    uint8x16x2_t result = simple_fold_ascii_u8x16x2(text);
    uint8x16x2_t previous = simple_fold_previous_bytes(text);
    uint8x16x2_t next = simple_fold_next_bytes(text);
    static uint8_t const offsets[16] = {0,0,0,0,0,0,0,0,0x10,0x20,0xE0,0,0,0,0,0};
    uint8x16_t offset_lut = vld1q_u8(offsets);
    for (size_t register_index = 0; register_index != 2; ++register_index) {
        uint8x16_t bytes = text.val[register_index];
        uint8x16_t after_d0 = vceqq_u8(previous.val[register_index], vdupq_n_u8(0xD0));
        uint8x16_t delta = vandq_u8(after_d0, vqtbl1q_u8(offset_lut, vshrq_n_u8(bytes, 4)));
        uint8x16_t needs_d1 = vandq_u8(
            vceqq_u8(bytes, vdupq_n_u8(0xD0)),
            vorrq_u8(simple_fold_byte_range(next.val[register_index], 0x80, 0x10),
                     simple_fold_byte_range(next.val[register_index], 0xA0, 0x10)));
        delta = vorrq_u8(delta, vandq_u8(needs_d1, vdupq_n_u8(1)));
        result.val[register_index] = vaddq_u8(result.val[register_index], delta);
    }
    return result;
}

SIMPLE_FOLD_NOINLINE uint32_t simple_fold_cyrillic_alarm(uint8x16x2_t text) {
    uint8x16x2_t previous = simple_fold_previous_bytes(text);
    uint8x16x2_t next = simple_fold_next_bytes(text);
    uint8x16_t any = vdupq_n_u8(0);
    for (size_t register_index = 0; register_index != 2; ++register_index) {
        uint8x16_t danger = vandq_u8(
            vandq_u8(vceqq_u8(previous.val[register_index], vdupq_n_u8(0xE1)),
                     vceqq_u8(text.val[register_index], vdupq_n_u8(0xB2))),
            simple_fold_byte_range(next.val[register_index], 0x80, 0x09));
        any = vorrq_u8(any, danger);
    }
    return vmaxvq_u8(any);
}

SIMPLE_FOLD_NOINLINE uint8x16x2_t simple_fold_armenian_kernel(uint8x16x2_t text) {
    uint8x16x2_t result = simple_fold_ascii_u8x16x2(text);
    uint8x16x2_t previous = simple_fold_previous_bytes(text);
    uint8x16x2_t minus_10;
    uint8x16x2_t plus_30;
    for (size_t register_index = 0; register_index != 2; ++register_index) {
        uint8x16_t bytes = text.val[register_index];
        uint8x16_t after_d4 = vceqq_u8(previous.val[register_index], vdupq_n_u8(0xD4));
        uint8x16_t after_d5 = vceqq_u8(previous.val[register_index], vdupq_n_u8(0xD5));
        uint8x16_t d4_upper = vandq_u8(after_d4, simple_fold_byte_range(bytes, 0xB1, 0x0F));
        uint8x16_t d5_low = vandq_u8(after_d5, simple_fold_byte_range(bytes, 0x80, 0x10));
        uint8x16_t d5_high = vandq_u8(after_d5, simple_fold_byte_range(bytes, 0x90, 0x07));
        minus_10.val[register_index] = vorrq_u8(d4_upper, d5_high);
        plus_30.val[register_index] = d5_low;
    }
    uint8x16x2_t lead_plus_one = simple_fold_next_bytes(minus_10);
    for (size_t register_index = 0; register_index != 2; ++register_index) {
        uint8x16_t delta = vandq_u8(minus_10.val[register_index], vdupq_n_u8(0xF0));
        delta = vorrq_u8(delta, vandq_u8(plus_30.val[register_index], vdupq_n_u8(0x30)));
        delta = vorrq_u8(delta, vandq_u8(lead_plus_one.val[register_index], vdupq_n_u8(1)));
        result.val[register_index] = vaddq_u8(result.val[register_index], delta);
    }
    return result;
}

SIMPLE_FOLD_NOINLINE uint32_t simple_fold_no_alarm(uint8x16x2_t text) {
    (void)text;
    return 0;
}

static uint8_t const simple_fold_greek_ce_deltas[64] = {
    0,0,0,0,0,0,0x26,0, 0x25,0x25,0x25,0,0,0,0xFF,0xFF,
    0,0x20,0x20,0x20,0x20,0x20,0x20,0x20, 0x20,0x20,0x20,0x20,0x20,0x20,0x20,0x20,
    0xE0,0xE0,0xE0,0xE0,0xE0,0xE0,0xE0,0xE0, 0xE0,0xE0,0xE0,0xE0,0,0,0,0,
    0,0,0,0,0,0,0,0, 0,0,0,0,0,0,0,0,
};
static uint8_t const simple_fold_greek_ce_promotes[64] = {
    0,0,0,0,0,0,0,0,0,0,0,0,1,0,1,1,
    0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,
    1,1,1,1,1,1,1,1,1,1,1,1,0,0,0,0,
    0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,
};

SIMPLE_FOLD_NOINLINE uint8x16x2_t simple_fold_greek_kernel(uint8x16x2_t text) {
    uint8x16x2_t result = simple_fold_ascii_u8x16x2(text);
    uint8x16x2_t previous = simple_fold_previous_bytes(text);
    uint8x16x4_t delta_lut = vld1q_u8_x4(simple_fold_greek_ce_deltas);
    uint8x16x4_t promote_lut = vld1q_u8_x4(simple_fold_greek_ce_promotes);
    uint8x16x2_t promote_second;
    uint8x16x2_t micro_second;
    uint8x16x2_t partial;
    for (size_t register_index = 0; register_index != 2; ++register_index) {
        uint8x16_t bytes = text.val[register_index];
        uint8x16_t before = previous.val[register_index];
        uint8x16_t continuation = simple_fold_byte_range(bytes, 0x80, 0x40);
        uint8x16_t after_ce = vandq_u8(vceqq_u8(before, vdupq_n_u8(0xCE)), continuation);
        uint8x16_t index = vandq_u8(bytes, vdupq_n_u8(0x3F));
        uint8x16_t delta = vandq_u8(vqtbl4q_u8(delta_lut, index), after_ce);
        promote_second.val[register_index] = vandq_u8(vqtbl4q_u8(promote_lut, index), after_ce);
        uint8x16_t final_sigma = vandq_u8(vceqq_u8(before, vdupq_n_u8(0xCF)),
                                          vceqq_u8(bytes, vdupq_n_u8(0x82)));
        uint8x16_t micro = vandq_u8(vceqq_u8(before, vdupq_n_u8(0xC2)),
                                    vceqq_u8(bytes, vdupq_n_u8(0xB5)));
        micro_second.val[register_index] = micro;
        delta = vorrq_u8(delta, vandq_u8(final_sigma, vdupq_n_u8(1)));
        partial.val[register_index] = vorrq_u8(delta, vandq_u8(micro, vdupq_n_u8(7)));
    }
    uint8x16x2_t promote_lead = simple_fold_next_bytes(promote_second);
    uint8x16x2_t micro_lead = simple_fold_next_bytes(micro_second);
    for (size_t register_index = 0; register_index != 2; ++register_index) {
        uint8x16_t delta = partial.val[register_index];
        delta = vorrq_u8(delta, vandq_u8(promote_lead.val[register_index], vdupq_n_u8(1)));
        delta = vorrq_u8(delta, vandq_u8(micro_lead.val[register_index], vdupq_n_u8(0x0C)));
        result.val[register_index] = vaddq_u8(result.val[register_index], delta);
    }
    return result;
}

SIMPLE_FOLD_NOINLINE uint32_t simple_fold_greek_alarm(uint8x16x2_t text) {
    uint8x16x2_t previous = simple_fold_previous_bytes(text);
    uint8x16_t any = vdupq_n_u8(0);
    for (size_t register_index = 0; register_index != 2; ++register_index) {
        uint8x16_t bytes = text.val[register_index];
        uint8x16_t before = previous.val[register_index];
        uint8x16_t second_9x = vorrq_u8(
            vorrq_u8(vceqq_u8(bytes, vdupq_n_u8(0x90)), vceqq_u8(bytes, vdupq_n_u8(0x91))),
            vorrq_u8(vceqq_u8(bytes, vdupq_n_u8(0x95)), vceqq_u8(bytes, vdupq_n_u8(0x96))));
        uint8x16_t second_bx = vorrq_u8(
            vorrq_u8(vceqq_u8(bytes, vdupq_n_u8(0xB0)), vceqq_u8(bytes, vdupq_n_u8(0xB1))),
            vorrq_u8(vceqq_u8(bytes, vdupq_n_u8(0xB4)), vceqq_u8(bytes, vdupq_n_u8(0xB5))));
        uint8x16_t danger = vandq_u8(vceqq_u8(before, vdupq_n_u8(0xCF)), vorrq_u8(second_9x, second_bx));
        danger = vorrq_u8(danger, vandq_u8(vceqq_u8(before, vdupq_n_u8(0xE2)),
                                           vceqq_u8(bytes, vdupq_n_u8(0x84))));
        danger = vorrq_u8(danger, vorrq_u8(vceqq_u8(bytes, vdupq_n_u8(0xE1)),
                                           vceqq_u8(bytes, vdupq_n_u8(0xCD))));
        any = vorrq_u8(any, danger);
    }
    return vmaxvq_u8(any);
}

SIMPLE_FOLD_NOINLINE uint8x16x2_t simple_fold_vietnamese_kernel(uint8x16x2_t text) {
    uint8x16x2_t result = simple_fold_ascii_u8x16x2(text);
    uint8x16x2_t previous = simple_fold_previous_bytes(text);
    uint8x16x2_t previous2 = simple_fold_previous_bytes(previous);
    uint8x16x4_t c4_lut = vld1q_u8_x4(simple_fold_central_c4_deltas);
    uint8x16x4_t c5_lut = vld1q_u8_x4(simple_fold_central_c5_deltas);
    for (size_t register_index = 0; register_index != 2; ++register_index) {
        uint8x16_t bytes = text.val[register_index];
        uint8x16_t before = previous.val[register_index];
        uint8x16_t before2 = previous2.val[register_index];
        uint8x16_t after_c3 = vceqq_u8(before, vdupq_n_u8(0xC3));
        uint8x16_t after_c4 = vceqq_u8(before, vdupq_n_u8(0xC4));
        uint8x16_t after_c5 = vceqq_u8(before, vdupq_n_u8(0xC5));
        uint8x16_t latin1 = vandq_u8(after_c3, simple_fold_byte_range(bytes, 0x80, 0x1F));
        latin1 = vbicq_u8(latin1, vceqq_u8(bytes, vdupq_n_u8(0x97)));
        uint8x16_t index = vandq_u8(bytes, vdupq_n_u8(0x3F));
        uint8x16_t latin_a = vorrq_u8(vandq_u8(vqtbl4q_u8(c4_lut, index), after_c4),
                                      vandq_u8(vqtbl4q_u8(c5_lut, index), after_c5));
        latin_a = vandq_u8(latin_a, simple_fold_byte_range(bytes, 0x80, 0x40));
        uint8x16_t c6_target = vandq_u8(vceqq_u8(before, vdupq_n_u8(0xC6)),
                                        vorrq_u8(vceqq_u8(bytes, vdupq_n_u8(0xA0)),
                                                 vceqq_u8(bytes, vdupq_n_u8(0xAF))));
        uint8x16_t after_e1_pair = vandq_u8(vceqq_u8(before2, vdupq_n_u8(0xE1)),
                                            simple_fold_byte_range(before, 0xB8, 0x04));
        uint8x16_t even = vceqq_u8(vandq_u8(bytes, vdupq_n_u8(1)), vdupq_n_u8(0));
        uint8x16_t excluded = vandq_u8(vceqq_u8(before, vdupq_n_u8(0xBA)),
                                       simple_fold_byte_range(bytes, 0x96, 0x0A));
        uint8x16_t e1_target = vandq_u8(vbicq_u8(after_e1_pair, excluded), even);
        uint8x16_t plus_one = vorrq_u8(latin_a, vorrq_u8(c6_target, e1_target));
        uint8x16_t delta = vorrq_u8(vandq_u8(latin1, vdupq_n_u8(0x20)),
                                    vandq_u8(plus_one, vdupq_n_u8(1)));
        result.val[register_index] = vaddq_u8(result.val[register_index], delta);
    }
    return result;
}

SIMPLE_FOLD_NOINLINE uint32_t simple_fold_vietnamese_alarm(uint8x16x2_t text) {
    uint8x16x2_t previous = simple_fold_previous_bytes(text);
    uint8x16x2_t next = simple_fold_next_bytes(text);
    uint8x16_t any = vdupq_n_u8(0);
    for (size_t register_index = 0; register_index != 2; ++register_index) {
        uint8x16_t bytes = text.val[register_index];
        uint8x16_t before = previous.val[register_index];
        uint8x16_t after = next.val[register_index];
        uint8x16_t danger = vandq_u8(vceqq_u8(before, vdupq_n_u8(0xC4)), vceqq_u8(bytes, vdupq_n_u8(0xBF)));
        danger = vorrq_u8(danger, vandq_u8(vceqq_u8(before, vdupq_n_u8(0xC5)),
                                           vorrq_u8(vceqq_u8(bytes, vdupq_n_u8(0xB8)),
                                                    vceqq_u8(bytes, vdupq_n_u8(0xBF)))));
        uint8x16_t e1_ba = vandq_u8(vceqq_u8(before, vdupq_n_u8(0xE1)), vceqq_u8(bytes, vdupq_n_u8(0xBA)));
        danger = vorrq_u8(danger, vandq_u8(e1_ba, vceqq_u8(after, vdupq_n_u8(0x9E))));
        uint8x16_t e2_84 = vandq_u8(vceqq_u8(before, vdupq_n_u8(0xE2)), vceqq_u8(bytes, vdupq_n_u8(0x84)));
        danger = vorrq_u8(danger, vandq_u8(e2_84, vorrq_u8(vceqq_u8(after, vdupq_n_u8(0xAA)),
                                                           vceqq_u8(after, vdupq_n_u8(0xAB)))));
        any = vorrq_u8(any, danger);
    }
    return vmaxvq_u8(any);
}

SIMPLE_FOLD_NOINLINE uint32_t simple_fold_georgian_alarm(uint8x16x2_t text) {
    uint8x16x2_t previous = simple_fold_previous_bytes(text);
    uint8x16x2_t next = simple_fold_next_bytes(text);
    uint8x16_t any = vdupq_n_u8(0);
    for (size_t register_index = 0; register_index != 2; ++register_index) {
        uint8x16_t bytes = text.val[register_index];
        uint8x16_t before = previous.val[register_index];
        uint8x16_t after = next.val[register_index];
        uint8x16_t after_e1 = vceqq_u8(before, vdupq_n_u8(0xE1));
        uint8x16_t danger = vandq_u8(after_e1, vceqq_u8(bytes, vdupq_n_u8(0xB2)));
        danger = vorrq_u8(danger, vandq_u8(vandq_u8(after_e1, vceqq_u8(bytes, vdupq_n_u8(0x82))),
                                           simple_fold_byte_range(after, 0xA0, 0x46)));
        danger = vorrq_u8(danger, vandq_u8(vceqq_u8(before, vdupq_n_u8(0xE2)),
                                           vceqq_u8(bytes, vdupq_n_u8(0xB4))));
        any = vorrq_u8(any, danger);
    }
    return vmaxvq_u8(any);
}

typedef uint8x16x2_t (*simple_fold_kernel_fn)(uint8x16x2_t);
typedef uint32_t (*simple_fold_alarm_fn)(uint8x16x2_t);

SIMPLE_FOLD_ALWAYS_INLINE int64_t simple_fold_scripted_index(
    simple_fold_kernel_fn fold, simple_fold_alarm_fn alarm,
    unsigned char const *haystack, size_t haystack_length,
    unsigned char const *needle, size_t needle_length,
    simple_fold_needle const *metadata) {
    unsigned char const *cursor = haystack;
    unsigned char const *end = haystack + haystack_length;
    size_t const window_length = metadata->length;
    size_t const second = metadata->probe_second;
    size_t const third = metadata->probe_third;
    size_t const last = window_length - 1;
    uint8x16_t const probe_first = vdupq_n_u8(metadata->bytes[0]);
    uint8x16_t const probe_second = vdupq_n_u8(metadata->bytes[second]);
    uint8x16_t const probe_third = vdupq_n_u8(metadata->bytes[third]);
    uint8x16_t const probe_last = vdupq_n_u8(metadata->bytes[last]);

    while ((size_t)(end - cursor) >= window_length) {
        size_t const available = (size_t)(end - cursor);
        size_t const chunk_length = available < 32 ? available : 32;
        size_t const valid_starts = chunk_length - window_length + 1;
        uint8x16x2_t text = available >= 32 ? vld1q_u8_x2(cursor) : simple_fold_load_padded(cursor, chunk_length);

        if (alarm(text) != 0)
            return simple_fold_unicode_index(haystack, haystack_length, needle, needle_length);

        uint8x16x2_t folded = fold(text);
        uint32_t matches = simple_fold_movemask(vceqq_u8(folded.val[0], probe_first),
                                                vceqq_u8(folded.val[1], probe_first));
        matches &= simple_fold_movemask(vceqq_u8(folded.val[0], probe_second),
                                        vceqq_u8(folded.val[1], probe_second)) >> second;
        matches &= simple_fold_movemask(vceqq_u8(folded.val[0], probe_third),
                                        vceqq_u8(folded.val[1], probe_third)) >> third;
        matches &= simple_fold_movemask(vceqq_u8(folded.val[0], probe_last),
                                        vceqq_u8(folded.val[1], probe_last)) >> last;
        matches &= simple_fold_mask_until(valid_starts);

        while (matches != 0) {
            size_t const candidate = (size_t)__builtin_ctz(matches);
            unsigned char const *candidate_pointer = cursor + candidate;
            if (simple_fold_verify(candidate_pointer, end, needle, needle + needle_length))
                return (int64_t)(candidate_pointer - haystack);
            matches &= matches - 1;
        }
        cursor += valid_starts;
    }

    /* A width-changing haystack rune can occupy fewer bytes than the fixed probe window. */
    if (cursor != end) {
        size_t retreat = (size_t)(cursor - haystack) < 3 ? (size_t)(cursor - haystack) : 3;
        unsigned char const *tail = cursor - retreat;
        int64_t tail_match = simple_fold_unicode_index(tail, (size_t)(end - tail), needle, needle_length);
        if (tail_match >= 0) return (int64_t)(tail - haystack) + tail_match;
    }
    return -1;
}

#define SIMPLE_FOLD_DEFINE_SCRIPTED(name, kernel, alarm)                                                   \
    SIMPLE_FOLD_NOINLINE int64_t simple_fold_##name##_index(                                               \
        unsigned char const *haystack, size_t haystack_length, unsigned char const *needle,                \
        size_t needle_length, simple_fold_needle const *metadata) {                                        \
        return simple_fold_scripted_index(kernel, alarm, haystack, haystack_length, needle, needle_length, \
                                          metadata);                                                        \
    }

SIMPLE_FOLD_DEFINE_SCRIPTED(western, simple_fold_western_kernel, simple_fold_western_alarm)
SIMPLE_FOLD_DEFINE_SCRIPTED(central, simple_fold_central_kernel, simple_fold_central_alarm)
SIMPLE_FOLD_DEFINE_SCRIPTED(cyrillic, simple_fold_cyrillic_kernel, simple_fold_cyrillic_alarm)
SIMPLE_FOLD_DEFINE_SCRIPTED(greek, simple_fold_greek_kernel, simple_fold_greek_alarm)
SIMPLE_FOLD_DEFINE_SCRIPTED(armenian, simple_fold_armenian_kernel, simple_fold_no_alarm)
SIMPLE_FOLD_DEFINE_SCRIPTED(vietnamese, simple_fold_vietnamese_kernel, simple_fold_vietnamese_alarm)
SIMPLE_FOLD_DEFINE_SCRIPTED(georgian, simple_fold_ascii_u8x16x2, simple_fold_georgian_alarm)

#undef SIMPLE_FOLD_DEFINE_SCRIPTED

// gocc: indexFoldSimpleNeon(haystack string, needle string) int
int64_t index_utf8_fold_simple_neon(unsigned char *haystack, uint64_t haystack_len,
                                    unsigned char *needle, uint64_t needle_len) {
    if (needle_len == 0) return 0;
    if (haystack_len == 0 || haystack_len > INT64_MAX || needle_len > INT64_MAX) return -1;

    if (simple_fold_is_ascii(needle, (size_t)needle_len) &&
        simple_fold_is_ascii(haystack, (size_t)haystack_len))
        return simple_fold_ascii_index(haystack, (size_t)haystack_len, needle, (size_t)needle_len);

    simple_fold_needle metadata;
    if (!simple_fold_analyze_needle(needle, (size_t)needle_len, &metadata) ||
        metadata.profile == SIMPLE_FOLD_PROFILE_ASCII)
        return simple_fold_unicode_index(haystack, (size_t)haystack_len, needle, (size_t)needle_len);

    switch (metadata.profile) {
        case SIMPLE_FOLD_PROFILE_WESTERN:
            return simple_fold_western_index(haystack, (size_t)haystack_len, needle, (size_t)needle_len, &metadata);
        case SIMPLE_FOLD_PROFILE_CENTRAL:
            return simple_fold_central_index(haystack, (size_t)haystack_len, needle, (size_t)needle_len, &metadata);
        case SIMPLE_FOLD_PROFILE_CYRILLIC:
            return simple_fold_cyrillic_index(haystack, (size_t)haystack_len, needle, (size_t)needle_len, &metadata);
        case SIMPLE_FOLD_PROFILE_GREEK:
            return simple_fold_greek_index(haystack, (size_t)haystack_len, needle, (size_t)needle_len, &metadata);
        case SIMPLE_FOLD_PROFILE_ARMENIAN:
            return simple_fold_armenian_index(haystack, (size_t)haystack_len, needle, (size_t)needle_len, &metadata);
        case SIMPLE_FOLD_PROFILE_VIETNAMESE:
            return simple_fold_vietnamese_index(haystack, (size_t)haystack_len, needle, (size_t)needle_len, &metadata);
        case SIMPLE_FOLD_PROFILE_GEORGIAN:
            return simple_fold_georgian_index(haystack, (size_t)haystack_len, needle, (size_t)needle_len, &metadata);
        default: break;
    }

    return simple_fold_unicode_index(haystack, (size_t)haystack_len, needle, (size_t)needle_len);
}
