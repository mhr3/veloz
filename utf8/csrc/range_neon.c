/*
 * Adapted from https://github.com/cyb70289/utf8
 */
#include <stdint.h>
#include <stdbool.h>
#include <arm_neon.h>

#include "range_scalar.h"

/*
 * A look pays from two blocks on, and at most 64 blocks in a row have to end
 * in ASCII for one. A failed look costs what three blocks do: there is none
 * with less than four left.
 */
#define UTF8_RANGE_SKIP_FIRST 1
#define UTF8_RANGE_SKIP_PAYS 128
#define UTF8_RANGE_SKIP_WANTED_MAX 64
#define UTF8_RANGE_SKIP_LEFT 256
#define UTF8_RANGE_SKIP_ALIGN 256
#include "range_skip.h"

/*
 * Every byte has to be within a range, which the three bytes in front of it
 * decide. Range table, map range index to min value and size; the ranges wrap
 * around and one of size 0 has nothing in it:
 * Index 0    : C2 ~ 7F (First Byte: not a continuation byte, nor C0 or C1)
 * Index 1    : 80 ~ BF (Second, Third, Fourth Byte)
 * Index 2    : A0 ~ BF (Second Byte after E0)
 * Index 3    : 80 ~ 9F (Second Byte after ED)
 * Index 4    : 90 ~ BF (Second Byte after F0)
 * Index 5    : 80 ~ 8F (Second Byte after F4)
 * Index 6    : illegal (Second Byte after F5 ~ FF)
 * Index 7~15 : not used
 *
 * F5 ~ FF pass as First Byte, it is the byte after them that is an error.
 */

static const uint8_t _range_min_tbl[] = {
    0xC2, 0x80, 0xA0, 0x80, 0x90, 0x80, 0x00, 0x00,
    0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
};
static const uint8_t _range_size_tbl[] = {
    0xBE, 0x40, 0x20, 0x20, 0x30, 0x10, 0x00, 0x00,
    0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
};

/*
 * Every byte a continuation is due at gets range index 1. This table is for
 * the First Bytes after which the Second Byte is not 80 ~ BF. It contains
 * "range index adjustment".
 * +------------+---------------+------------------+----------------+
 * | First Byte | original range| range adjustment | adjusted range |
 * +------------+---------------+------------------+----------------+
 * | E0         | 1             | 1                | 2              |
 * +------------+---------------+------------------+----------------+
 * | ED         | 1             | 2                | 3              |
 * +------------+---------------+------------------+----------------+
 * | F0         | 1             | 3                | 4              |
 * +------------+---------------+------------------+----------------+
 * | F4         | 1             | 4                | 5              |
 * +------------+---------------+------------------+----------------+
 * | F5 ~ FF    | 1             | 5                | 6 (illegal)    |
 * +------------+---------------+------------------+----------------+
 * - The idea is to minus byte with E0, use the result(0~31) as the index to
 *   lookup the adjustment. Everything below E0 is outside of the table,
 *   which gives 0.
 */
static const uint8_t _range_adjust_tbl[] = {
    /* E0 */ 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 2, 0, 0,
    /* F0 */ 3, 0, 0, 0, 4, 5, 5, 5, 5, 5, 5, 5, 5, 5, 5, 5,
};

/* Returns the bytes of input that are within their range */
static inline uint8x16_t utf8_range_process_block(const uint8x16_t input, const uint8x16_t prev_input,
    const uint8x16_t const_c0, const uint8x16_t const_e0, const uint8x16_t const_f0,
    const uint8x16x2_t range_adjust_tbl, const uint8x16_t range_min_tbl, const uint8x16_t range_size_tbl)
{
    /* What is 1, 2 and 3 bytes in front of every byte */
    const uint8x16_t prev1 = vextq_u8(prev_input, input, 15);
    const uint8x16_t prev2 = vextq_u8(prev_input, input, 14);
    const uint8x16_t prev3 = vextq_u8(prev_input, input, 13);

    /* Adjust Second Byte range for special First Bytes(E0,ED,F0,F4) */
    /* See _range_adjust_tbl[] definition for details */
    const uint8x16_t range_adjust = vqtbl2q_u8(range_adjust_tbl, vsubq_u8(prev1, const_e0));

    /* Is a continuation due: Second Byte after C0 ~ FF, */
    /* Third Byte after E0 ~ FF, Fourth Byte after F0 ~ FF */
    uint8x16_t continuation = vcgeq_u8(prev1, const_c0);
    continuation = vorrq_u8(continuation, vcgeq_u8(prev2, const_e0));
    continuation = vorrq_u8(continuation, vcgeq_u8(prev3, const_f0));

    /*
     * Range index 1 where a continuation is due, with the adjustment on top,
     * and 0 for a First Byte: continuation is all ones where it holds, which
     * is -1, and taking that away adds the 1. There is no adjustment without
     * a continuation.
     *
     * A First Byte where a continuation is due gets the range of that
     * continuation, which makes it an error: no range but 0 has First Bytes
     * in it. That covers the First Bytes that overlap as well, where the
     * range index of the bytes after them can be wrong.
     */
    const uint8x16_t range = vsubq_u8(range_adjust, continuation);

    /* Load min value and size per calculated range index */
    const uint8x16_t minv = vqtbl1q_u8(range_min_tbl, range);
    const uint8x16_t sizev = vqtbl1q_u8(range_size_tbl, range);

    /* Check value range */
    return vcltq_u8(vsubq_u8(input, minv), sizev);
}

static inline bool utf8_range_is_ascii8(const unsigned char *src)
{
    uint64_t data64;
    __builtin_memcpy(&data64, src, sizeof(data64));

    return (data64 & 0x8080808080808080ull) == 0;
}

static inline bool utf8_range_is_ascii64(const unsigned char *src)
{
    const uint8x16x4_t input = vld1q_u8_x4(src);
    const uint8x16_t any = vorrq_u8(vorrq_u8(input.val[0], input.val[1]), vorrq_u8(input.val[2], input.val[3]));
    /* All ones in the bytes that are not ASCII: the maximum of four bytes at once does not tell of each of them */
    const uint8x16_t not_ascii = vcltzq_s8(vreinterpretq_s8_u8(any));

    return vmaxvq_u32(vreinterpretq_u32_u8(not_ascii)) == 0;
}

/* Tells whether the len bytes at src are ASCII, for less than 8 of them */
static inline bool utf8_range_is_ascii_tail(const unsigned char *src, int64_t len)
{
    if (len >= 4)
    {
        /* The first four and the last four, which is all of them */
        uint32_t first, last;
        __builtin_memcpy(&first, src, sizeof(first));
        __builtin_memcpy(&last, src + len - 4, sizeof(last));

        return ((first | last) & 0x80808080u) == 0;
    }

    if (len == 0)
        return true;

    /* 1 to 3 of them: the first one, the one in the middle and the last one */
    return ((src[0] | src[len >> 1] | src[len - 1]) & 0x80) == 0;
}

// gocc: ValidString(s string) bool
// gocc-variant: Valid(s []byte) bool
bool utf8_valid_range(const unsigned char *src, int64_t src_len)
{
    /*
     * The ASCII at the start, nothing is due there: 64 and then 8 bytes at a
     * time, and what an input that is ASCII alone has left after that in one
     * go, so that the scalar code gets none of it.
     */
    utf8_range_skip_ascii(&src, &src_len);
    while (src_len >= 8 && utf8_range_is_ascii8(src))
    {
        src += 8;
        src_len -= 8;
    }
    if (src_len < 8 && utf8_range_is_ascii_tail(src, src_len))
        return true;

    if (src_len > 16)
    {
        uint8x16_t prev_input = vdupq_n_u8(0);
        uint8x16_t valid = vdupq_n_u8(0xFF);

        /* Cached tables */
        const uint8x16_t range_min_tbl = vld1q_u8(_range_min_tbl);
        const uint8x16_t range_size_tbl = vld1q_u8(_range_size_tbl);
        const uint8x16x2_t range_adjust_tbl = vld1q_u8_x2(_range_adjust_tbl);

        /* Cached values */
        const uint8x16_t const_c0 = vdupq_n_u8(0xC0);
        const uint8x16_t const_e0 = vdupq_n_u8(0xE0);
        const uint8x16_t const_f0 = vdupq_n_u8(0xF0);

        /* Whether to look for ASCII in front of the next block, see range_skip.h */
        utf8_range_skip skip = UTF8_RANGE_SKIP_INIT;
        bool look = false;

        while (src_len >= 64)
        {
            if (look)
            {
                const int64_t before = src_len;

                utf8_range_skip_ascii(&src, &src_len);
                utf8_range_skip_done(&skip, before - src_len);
                if (src_len < 64)
                    break;
            }

            const uint8x16x4_t input = vld1q_u8_x4(src);

            const uint8x16_t valid0 = utf8_range_process_block(input.val[0], prev_input,
                                          const_c0, const_e0, const_f0,
                                          range_adjust_tbl, range_min_tbl, range_size_tbl);
            const uint8x16_t valid1 = utf8_range_process_block(input.val[1], input.val[0],
                                          const_c0, const_e0, const_f0,
                                          range_adjust_tbl, range_min_tbl, range_size_tbl);
            const uint8x16_t valid2 = utf8_range_process_block(input.val[2], input.val[1],
                                          const_c0, const_e0, const_f0,
                                          range_adjust_tbl, range_min_tbl, range_size_tbl);
            const uint8x16_t valid3 = utf8_range_process_block(input.val[3], input.val[2],
                                          const_c0, const_e0, const_f0,
                                          range_adjust_tbl, range_min_tbl, range_size_tbl);
            prev_input = input.val[3];

            valid = vandq_u8(vandq_u8(valid0, valid1), vandq_u8(valid2, valid3));
            if (vminvq_u32(vreinterpretq_u32_u8(valid)) != UINT32_MAX)
                return false;

            src += 64;
            src_len -= 64;

            /*
             * ASCII at the end of the block leaves nothing due after it, and
             * the ASCII that follows is valid as it is. The last bytes of
             * prev_input are ASCII as well, which is all the block after the
             * ASCII needs of it.
             */
            look = utf8_range_skip_due(&skip, utf8_range_is_ascii8(src - 8), src_len);
        }

        while (src_len >= 16)
        {
            const uint8x16_t input = vld1q_u8(src);

            valid = vandq_u8(valid, utf8_range_process_block(input, prev_input,
                                        const_c0, const_e0, const_f0,
                                        range_adjust_tbl, range_min_tbl, range_size_tbl));
            prev_input = input;

            src += 16;
            src_len -= 16;
        }

        if (vminvq_u32(vreinterpretq_u32_u8(valid)) != UINT32_MAX)
            return false;

        /* Find previous token (not 80~BF) */
        int lookahead = 0;
        if ((int8_t)src[-1] > (int8_t)0xBF)
            lookahead = 1;
        else if ((int8_t)src[-2] > (int8_t)0xBF)
            lookahead = 2;
        else if ((int8_t)src[-3] > (int8_t)0xBF)
            lookahead = 3;

        src -= lookahead;
        src_len += lookahead;
    }

    return utf8_valid_scalar(src, src_len);
}
