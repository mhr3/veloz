#include <stdint.h>
#include <stdbool.h>

/*
 * When a kernel looks for ASCII to step over.
 *
 * After a block that ends in ASCII nothing is due, and the ASCII that follows
 * is valid as it is: a kernel can step over it 64 bytes at a time, at a
 * fraction of what the range check costs. Finding out whether ASCII follows
 * is a branch on the text, though, and one the processor guesses wrong costs
 * as much as the range check of a few blocks. Text that has ASCII and other
 * characters mixed makes it guess wrong time and again, and checking all of
 * such text is faster than stepping over the little ASCII it has in a row.
 *
 * So a kernel asks before it looks: utf8_range_skip_due() with whether what
 * it checked ended in ASCII, and when it did look it tells how far it got, to
 * utf8_range_skip_done().
 *
 * - A look is due once `wanted` checks in a row ended in ASCII. That is
 *   UTF8_RANGE_SKIP_FIRST at the start, which is one where a look that fails
 *   costs little: text with a character outside of ASCII now and then is
 *   common, and has the most to gain.
 * - A look that steps over UTF8_RANGE_SKIP_PAYS bytes or more sets wanted
 *   back to one. A look that does not multiplies it: by 8 as long as none has
 *   paid, by 2 once one has, up to UTF8_RANGE_SKIP_WANTED_MAX. Mixed text is
 *   left alone after two looks, and text with long runs of ASCII keeps being
 *   looked at when a few characters in a row end a run early.
 * - There is no look with less than UTF8_RANGE_SKIP_LEFT bytes left: it
 *   could not gain what it costs when no ASCII follows.
 *
 * A kernel sets these limits and UTF8_RANGE_SKIP_ALIGN before it includes
 * this.
 */
typedef struct
{
    int64_t ascii_ends; /* checks in a row that ended in ASCII */
    int64_t wanted;     /* how many of them it takes for a look */
    int64_t shift;      /* what a look that does not pay shifts wanted by */
} utf8_range_skip;

#define UTF8_RANGE_SKIP_INIT {0, UTF8_RANGE_SKIP_FIRST, 3}

/*
 * Tells whether to look for ASCII after a check, given whether what it
 * checked ended in ASCII and how many bytes are left.
 */
static inline bool utf8_range_skip_due(utf8_range_skip *skip, bool ends_in_ascii, int64_t left)
{
    skip->ascii_ends = ends_in_ascii ? skip->ascii_ends + 1 : 0;

    return (skip->ascii_ends >= skip->wanted) & (left >= UTF8_RANGE_SKIP_LEFT);
}

/* Takes how many bytes a look stepped over */
static inline void utf8_range_skip_done(utf8_range_skip *skip, int64_t skipped)
{
    if (skipped >= UTF8_RANGE_SKIP_PAYS)
    {
        skip->wanted = 1;
        skip->shift = 1;
    }
    else
    {
        const int64_t wanted = skip->wanted << skip->shift;

        skip->wanted = wanted < UTF8_RANGE_SKIP_WANTED_MAX ? wanted : UTF8_RANGE_SKIP_WANTED_MAX;
    }
}

/* Tells whether the 64 bytes at src are ASCII, a kernel has its own */
static inline bool utf8_range_is_ascii64(const unsigned char *src);

/*
 * Steps over the ASCII at src, 64 bytes at a time. The first
 * UTF8_RANGE_SKIP_ALIGN bytes of it as they come; a run longer than that
 * from a multiple of 64 on, where no read is in two cache lines, which takes
 * going back over a little of the ASCII in front of it.
 */
static inline void utf8_range_skip_ascii(const unsigned char **src, int64_t *src_len)
{
    /* The last place 64 bytes can be read at, there is none in a short input */
    const int64_t last64 = *src_len - 64;
    /* The same of the bytes that are taken as they come */
    const int64_t last_unaligned = last64 < UTF8_RANGE_SKIP_ALIGN - 64 ? last64 : UTF8_RANGE_SKIP_ALIGN - 64;
    int64_t at = 0;

    while (at <= last_unaligned && utf8_range_is_ascii64(*src + at))
        at += 64;

    if (at == UTF8_RANGE_SKIP_ALIGN)
    {
        at -= (int64_t)((uintptr_t)(*src + at) & 63);
        while (at <= last64 && utf8_range_is_ascii64(*src + at))
            at += 64;
    }

    *src += at;
    *src_len -= at;
}
