// Compiled after resident/kernels.cu. Decode and prefill have separate
// entry points so a single token does not reserve the prefill accumulators.
using Vec = float __attribute__((ext_vector_type(4)));
struct Pair { Vec lo, hi; };

// Q6_K blocks alternate between two- and four-byte alignment.
DEVICE U32 word(const Byte *p) {
    U32 v;
    __builtin_memcpy(&v, p, sizeof(v));
    return v;
}

DEVICE int q3_scale(const Byte *p, int group) {
    const int lo = (p[96 + (group & 7)] >> (4 * (group >> 3))) & 15;
    const int hi = (p[104 + (group & 3)] >> (2 * (group >> 2))) & 3;
    return (lo | (hi << 4)) - 32;
}

// Each lane unpacks eight weights. Paired groups in the K formats share
// packed bytes but their input columns are 32 or 64 positions apart.
template <int kind>
DEVICE Pair unpack8(const Matrix &w, const Byte *row, int r, int block, int lane) {
    Pair v;
    if (kind == Q4K || kind == Q5K) {
        const Byte *p = row + block * (kind == Q4K ? 144 : 176);
        const Half *s = reinterpret_cast<const Half *>(p + 4);
        const int part = lane >> 3;
        const U32 a = s[part & 1], b = s[2 + (part & 1)], c = s[4 + (part & 1)];
        const U32 scales = part < 2 ? a & 0x3f3f : (c & 0x0f0f) | ((a >> 2) & 0x3030);
        const U32 mins = part < 2 ? b & 0x3f3f : ((c >> 4) & 0x0f0f) | ((b >> 2) & 0x3030);
        const float d = read_half(p), m = read_half(p + 2);
        const U32 bits = word(p + (kind == Q4K ? 16 : 48) + 4 * lane);
        const U32 high = kind == Q4K ? 0 : word(p + 16 + 4 * (lane & 7)) >> (2 * part);
        const U32 low = (bits & 0x0f0f0f0f) | ((high & 0x01010101) << 4);
        const U32 upper = ((bits >> 4) & 0x0f0f0f0f) | ((high & 0x02020202) << 3);
        #pragma unroll
        for (int k = 0; k < 4; ++k) {
            v.lo[k] = d * (scales & 63) * ((low >> (8*k)) & 31) - m * (mins & 63);
            v.hi[k] = d * (scales >> 8) * ((upper >> (8*k)) & 31) - m * (mins >> 8);
        }
    } else if (kind == Q2K || kind == Q3K) {
        const Byte *p = row + block * (kind == Q2K ? 84 : 110);
        const int half = lane >> 4, part = (lane >> 3) & 1, col = 4 * (lane & 7);
        const int group = half * 8 + ((lane >> 2) & 3);
        const U32 bits = word(p + (kind == Q2K ? 16 : 32) + half * 32 + col) >> (2 * part);
        if (kind == Q2K) {
            const float d = read_half(p + 80), m = read_half(p + 82);
            const int a = p[group], b = p[group + 4];
            #pragma unroll
            for (int k = 0; k < 4; ++k) {
                v.lo[k] = d * (a & 15) * ((bits >> (8*k)) & 3) - m * (a >> 4);
                v.hi[k] = d * (b & 15) * ((bits >> (8*k+4)) & 3) - m * (b >> 4);
            }
        } else {
            const float d = read_half(p + 108);
            const float d0 = d * q3_scale(p, group), d1 = d * q3_scale(p, group+4);
            const U32 high = word(p + col) >> (half * 4 + part);
            const U32 lo = (bits & 0x03030303) | ((high & 0x01010101) << 2);
            const U32 hi = ((bits >> 4) & 0x03030303) | (high & 0x04040404);
            #pragma unroll
            for (int k = 0; k < 4; ++k) {
                v.lo[k] = (int((lo >> (8*k)) & 7) - 4) * d0;
                v.hi[k] = (int((hi >> (8*k)) & 7) - 4) * d1;
            }
        }
    } else if (kind == Q6K) {
        const Byte *p = row + block * 210;
        const U32 low = word(p + 4 * lane);
        const U32 high = word(p + 128 + (lane >> 4) * 32 + (lane & 7) * 4) >> (2 * ((lane >> 3) & 1));
        const int group = (lane >> 4) * 8 + ((lane >> 2) & 3);
        const float d = read_half(p + 208);
        const float d0 = d * static_cast<signed char>(p[192 + group]);
        const float d1 = d * static_cast<signed char>(p[196 + group]);
        const U32 lo = (low & 0x0f0f0f0f) | ((high & 0x03030303) << 4);
        const U32 hi = ((low >> 4) & 0x0f0f0f0f) | (high & 0x30303030);
        #pragma unroll
        for (int k = 0; k < 4; ++k) {
            v.lo[k] = (int((lo >> (8*k)) & 63) - 32) * d0;
            v.hi[k] = (int((hi >> (8*k)) & 63) - 32) * d1;
        }
    } else if (kind == Int4) {
        const int j = block * 256 + lane * 8;
        const U32 bits = word(row + j/2);
        const float scale = read_half(w.scales + 2 * (r * (w.cols/32) + (j >> 5)));
        #pragma unroll
        for (int k = 0; k < 4; ++k) {
            v.lo[k] = (int((bits >> (4*k)) & 15) - 8) * scale;
            v.hi[k] = (int((bits >> (4*k+16)) & 15) - 8) * scale;
        }
    } else {
        const int j = block * 256 + lane * 8;
        const U32 a = word(row + j), b = word(row + j + 4);
        const float scale = reinterpret_cast<const float *>(w.scales)[r];
        #pragma unroll
        for (int k = 0; k < 4; ++k) {
            v.lo[k] = static_cast<signed char>(a >> (8*k)) * scale;
            v.hi[k] = static_cast<signed char>(b >> (8*k)) * scale;
        }
    }
    return v;
}

// Explicit FP32 FMAs help Q6_K decode on RDNA 4. Keep the existing
// multiply-add expressions for prefill and other formats.
template <int kind, int tile>
DEVICE float accumulate4(float sum, Vec x, Vec v) {
    #pragma unroll
    for (int i = 0; i < 4; ++i) {
        if (kind == Q6K && tile == 1)
            sum = fmaf(x[i], v[i], sum);
        else
            sum += x[i] * v[i];
    }
    return sum;
}

template <int kind, int rows, int tile, int columns = 0>
DEVICE void project_tile(Matrix w, const float *input, int input_stride, const float *bias,
                         float *out, int out_stride, int count) {
    if (columns) w.cols = columns;
    const int row = block_x() * rows;
    if (row >= w.rows) return;
    const int lane = thread(), start = tile == 1 ? 0 : block_y() * tile;
    if (kind >= 0) w.kind = kind;
    const int stride = row_bytes(w);
    const Byte *data = w.values + U64(row) * stride;
    // A wave reuses each unpacked weight across the token tile and each
    // activation across output rows. Tail tokens are masked at writeback.
    float sums[tile][rows] = {};
    if (kind >= 0) {
        constexpr bool pair32 = kind == Q4K || kind == Q5K;
        constexpr bool pair64 = kind == Q2K || kind == Q3K || kind == Q6K;
        const int offset = pair32 ? (lane >> 3) * 64 + (lane & 7) * 4
                         : pair64 ? (lane >> 4) * 128 + (lane & 15) * 4 : lane * 8;
        constexpr int delta = pair32 ? 32 : pair64 ? 64 : 4;
        // Limit live packed blocks for formats with extra scale or high-bit planes.
        constexpr bool extra_planes = kind == Q2K || kind == Q3K || kind == Q5K;
        constexpr int blocks = extra_planes ? 3 : (kind == Q4K || kind == Q6K ? 4 : 6);
        constexpr int unroll_blocks = tile > 1 ? 1 : (columns ? columns / 256 : blocks);
        #pragma unroll unroll_blocks
        for (int block = 0; block < w.cols/256; ++block) {
            const int j = block * 256 + offset;
            Pair values[rows];
            #pragma unroll
            for (int r = 0; r < rows; ++r) {
                const int idx = min_i(r, w.rows - 1 - row);
                values[r] = unpack8<kind>(w, data + U64(idx) * stride, row + idx, block, lane);
            }
            #pragma unroll
            for (int t = 0; t < tile; ++t) {
                const int token = min_i(start + t, count - 1);
                const float *src = input + token * input_stride + j;
                Vec x = *reinterpret_cast<const Vec *>(src);
                Vec y = *reinterpret_cast<const Vec *>(src + delta);
                #pragma unroll
                for (int r = 0; r < rows; ++r) {
                    sums[t][r] = accumulate4<kind, tile>(sums[t][r], x, values[r].lo);
                    sums[t][r] = accumulate4<kind, tile>(sums[t][r], y, values[r].hi);
                }
            }
        }
    }
    if (kind < 0 || kind == Int4 || kind == Int8) {
        // Integer rows can end in a partial block. Use four adjacent values
        // per lane here, leaving the 256-column loop free of bounds checks.
        constexpr int step = kind < 0 ? 1 : 4;
        const int tail = kind < 0 ? 0 : (w.cols / 256) * 256;
        for (int j = tail + step * lane; j < w.cols; j += step * warp_width) {
            #pragma unroll
            for (int r = 0; r < rows; ++r) {
                if (row + r >= w.rows) break;
                float v[step];
                #pragma unroll
                for (int k = 0; k < step; ++k)
                    v[k] = weight_value(w, data + U64(r) * stride, row + r, j + k);
                #pragma unroll
                for (int t = 0; t < tile; ++t) {
                    const float *x = input + min_i(start + t, count - 1) * input_stride + j;
                    #pragma unroll
                    for (int k = 0; k < step; ++k) sums[t][r] += x[k] * v[k];
                }
            }
        }
    }
    // A wave reduction gives every lane the same sum. Assign one lane
    // per token to combine the tail checks and write all rows together.
    static_assert(tile <= warp_width);
    float result[rows] = {};
    #pragma unroll
    for (int t = 0; t < tile; ++t) {
        #pragma unroll
        for (int r = 0; r < rows; ++r) {
            const float sum = warp_reduce<false>(sums[t][r]);
            if (lane == t) result[r] = sum;
        }
    }
    if (lane >= tile || start + lane >= count) return;
    #pragma unroll
    for (int r = 0; r < rows; ++r) {
        if (row + r >= w.rows) break;
        out[(start + lane) * out_stride + row + r] = result[r] + (bias ? bias[row + r] : 0.f);
    }
}

// Expose all six or ten independent packed block loads for the two common
// PLaMo hidden widths. Prefill needs the registers for its token tile.
template <int kind, int rows, int tile>
DEVICE void project_k(Matrix w, const float *input, int input_stride, const float *bias,
                      float *out, int out_stride, int count) {
    if (tile == 1 && w.cols == 1536)
        project_tile<kind, rows, tile, 1536>(w, input, input_stride, bias, out, out_stride, count);
    else if (tile == 1 && w.cols == 2560)
        project_tile<kind, rows, tile, 2560>(w, input, input_stride, bias, out, out_stride, count);
    else
        project_tile<kind, rows, tile>(w, input, input_stride, bias, out, out_stride, count);
}

template <int rows, int tile>
DEVICE void project_rows(Matrix w, const float *input, int input_stride, const float *bias,
                         float *out, int out_stride, int count) {
    if (w.kind == Q4K)
        project_k<Q4K, rows, tile>(w, input, input_stride, bias, out, out_stride, count);
    else if (w.kind == Q6K)
        project_k<Q6K, rows, tile>(w, input, input_stride, bias, out, out_stride, count);
    else if (w.kind == Q2K)
        project_tile<Q2K, rows, tile>(w, input, input_stride, bias, out, out_stride, count);
    else if (w.kind == Q3K)
        project_tile<Q3K, rows, tile>(w, input, input_stride, bias, out, out_stride, count);
    else if (w.kind == Q5K)
        project_tile<Q5K, rows, tile>(w, input, input_stride, bias, out, out_stride, count);
    else if (w.kind == Int8 && (w.cols | input_stride) % 4 == 0)
        project_tile<Int8, rows, tile>(w, input, input_stride, bias, out, out_stride, count);
    else if (w.kind == Int4 && w.cols % 32 == 0 && w.group_shift == 5)
        project_tile<Int4, rows, tile>(w, input, input_stride, bias, out, out_stride, count);
    else
        project_tile<-1, rows, tile>(w, input, input_stride, bias, out, out_stride, count);
}

KERNEL __launch_bounds__(warp_width) void project(Matrix w, const float *input, int input_stride,
                    const float *bias, float *out, int out_stride) {
    project_rows<1, 1>(w, input, input_stride, bias, out, out_stride, 1);
}

KERNEL __launch_bounds__(warp_width) void project_prefill(Matrix w, const float *input, int input_stride,
                    const float *bias, float *out, int out_stride, int count) {
    project_rows<4, 16>(w, input, input_stride, bias, out, out_stride, count);
}

// Load each input once and carry the residual across both reductions.
// Each lane accumulates the same columns in the same order as the general loop.
template <int width>
DEVICE void residual_fixed(float *hidden, const float *update, const float *post,
                          const float *next, float *norm, float eps) {
    static_assert(width % block_width == 0);
    SHARED float reduction[block_width / warp_width];
    constexpr int n = width / block_width;
    const int base = block_x() * width + thread();
    float in[n], x[n], mult[n], gain[n];
    float sum = 0.f;
    #pragma unroll
    for (int i = 0; i < n; ++i) {
        const int j = i * block_width;
        in[i] = update[base + j];
        x[i] = hidden[base + j];
        mult[i] = post[thread() + j];
        gain[i] = next[thread() + j];
        sum = fmaf(in[i], in[i], sum);
    }
    const float scale = reciprocal_sqrt(block_reduce<false>(sum, reduction) / width + eps);
    sum = 0.f;
    #pragma unroll
    for (int i = 0; i < n; ++i) {
        // Round the post-normalized value before adding it to the residual.
        #pragma clang fp contract(off)
        x[i] += in[i] * scale * mult[i];
        hidden[base + i * block_width] = x[i];
        sum = fmaf(x[i], x[i], sum);
    }
    const float inv = reciprocal_sqrt(block_reduce<false>(sum, reduction) / width + eps);
    #pragma unroll
    for (int i = 0; i < n; ++i)
        norm[base + i * block_width] = x[i] * inv * gain[i];
}

// Post-normalization, the residual add and the following pre-normalization
// touch the same hidden vector. Keep them in one block per token.
KERNEL void residual_norm(float *hidden, const float *update, const float *post,
                          const float *next, float *norm, int width, float eps) {
    if (post && next) {
        if (width == 1536)
            return residual_fixed<1536>(hidden, update, post, next, norm, eps);
        if (width == 2560)
            return residual_fixed<2560>(hidden, update, post, next, norm, eps);
    }
    SHARED float reduction[block_width / warp_width];
    const int base = block_x() * width;
    const float *src = update + base;
    float *x = hidden + base;
    float scale = 1.f;
    if (post) {
        float sum = 0.f;
        #pragma unroll 4
        for (int j = thread(); j < width; j += block_width) sum += src[j] * src[j];
        scale = reciprocal_sqrt(block_reduce<false>(sum, reduction) / width + eps);
    }
    float sum = 0.f;
    #pragma unroll 4
    for (int j = thread(); j < width; j += block_width) {
        const float v = x[j] + (post ? src[j] * scale * post[j] : src[j]);
        x[j] = v;
        sum += v * v;
    }
    if (next) {
        scale = reciprocal_sqrt(block_reduce<false>(sum, reduction) / width + eps);
        #pragma unroll 4
        for (int j = thread(); j < width; j += block_width)
            norm[base + j] = x[j] * scale * next[j];
    }
}

// Adjacent positions in a contiguous KV span have a fixed stride. Issue
// several loads together while preserving the serial FP32 accumulation.
template <int stride>
DEVICE float weighted_values(float sum, const float *scores, const float *v, int length) {
    constexpr int span = 16;
    int j = 0;
    #pragma unroll 4
    for (; j + span <= length; j += span) {
        #pragma unroll
        for (int i = 0; i < span; ++i) sum += scores[j + i] * v[(j + i) * stride];
    }
    #pragma unroll 8
    for (; j < length; ++j) sum += scores[j] * v[j * stride];
    return sum;
}

constexpr int score_tile = 256;
constexpr int decode_threads = 1024;
constexpr int decode_waves = decode_threads / warp_width;

// Each wave reads its keys together so their loads can overlap. Pad the last
// tile with the last valid key. Softmax only consumes scores below length.
DEVICE void score_keys_128(const float *q, const float *keys, int stride, int length, float *scores) {
    constexpr int steps = score_tile / decode_waves;
    static_assert(score_tile % decode_waves == 0);
    const int lane = thread() % warp_width, wave = thread() / warp_width;
    const Vec x = reinterpret_cast<const Vec *>(q)[lane];
    Vec loaded[steps];
    #pragma unroll
    for (int i = 0; i < steps; ++i) {
        const int j = min_i(wave + i * decode_waves, length - 1);
        loaded[i] = reinterpret_cast<const Vec *>(keys + j * stride)[lane];
    }
    #pragma unroll
    for (int i = 0; i < steps; ++i) {
        float dot = 0.f;
        #pragma unroll
        for (int k = 0; k < 4; ++k) dot += x[k] * loaded[i][k];
        dot = warp_reduce<false>(dot);
        if (lane == 0) scores[wave + i * decode_waves] = dot * reciprocal_sqrt(128);
    }
}

// Accumulate softmax in bounded chunks, retaining scores in shared memory.
// A workgroup owns a query head and each wave computes one dot product.
template <int threads>
DEVICE void attend_impl(Attention a, int slots) {
    SHARED float scores[score_tile];
    SHARED float reduction[threads / warp_width];
    // Decode uses additional waves for the independent key dot products.
    // Only the first four waves contribute to block_reduce, as in prefill.
    // Every wave must reach its barriers and have space for its partial.
    const bool active = thread() < block_width;
    const int first_score = active ? thread() : score_tile;
    const int token = block_y() + a.position, head = block_x();
    const int end = control.pos + token + 1;
    const int first = max_i(0, end - a.capacity);
    const int kv = head / (a.heads / a.kv_heads) * a.dim;
    const int stride = a.kv_heads * a.dim;
    const float *q = a.q + token * a.stride + head * a.q_head_stride;
    float *out = a.out + (block_y() * a.heads + head) * a.dim;
    for (int col0 = 0; col0 < a.dim; col0 += block_width) {
        const int col = col0 + thread();
        const bool has_column = active && col < a.dim;
        float peak = -3.402823466e38f, denom = 0.f, value = 0.f;
        for (int base = first; base < end; base += score_tile) {
            const int length = min_i(score_tile, end - base), start = base % slots;
            const bool contiguous = threads == decode_threads && length <= slots - start;
            if (contiguous && a.dim == 128 && length >= 2 * decode_waves) {
                score_keys_128(q, a.cache_k + U64(start) * stride + kv, stride, length, scores);
            } else {
                const int lane = thread() % warp_width;
                for (int j = thread() / warp_width; j < length; j += threads / warp_width) {
                    const int slot = start + j < slots ? start + j : start + j - slots;
                    const float *k = a.cache_k + U64(slot) * stride + kv;
                    float dot = 0.f;
                    if (a.dim == 128) {
                        const Vec x = reinterpret_cast<const Vec *>(q)[lane];
                        const Vec y = reinterpret_cast<const Vec *>(k)[lane];
                        #pragma unroll
                        for (int i = 0; i < 4; ++i) dot += x[i] * y[i];
                    } else {
                        for (int i = lane; i < a.dim; i += warp_width) dot += q[i] * k[i];
                    }
                    dot = warp_reduce<false>(dot);
                    if (lane == 0) scores[j] = dot * reciprocal_sqrt(a.dim);
                }
            }
            barrier();
            float high = peak;
            for (int j = first_score; j < length; j += block_width) high = max_f(high, scores[j]);
            high = block_reduce<true>(high, reduction);
            const float old = exp_f(peak - high);
            peak = high;
            float sum = 0.f;
            for (int j = first_score; j < length; j += block_width) {
                const float v = exp_f(scores[j] - peak);
                scores[j] = v;
                sum += v;
            }
            denom = denom * old + block_reduce<false>(sum, reduction);
            value *= old;
            if (has_column) {
                const float *v = a.cache_v + U64(start) * stride + kv + col;
                if (contiguous && stride == 128)
                    value = weighted_values<128>(value, scores, v, length);
                else if (contiguous && stride == 512)
                    value = weighted_values<512>(value, scores, v, length);
                else {
                    #pragma unroll 16
                    for (int j = 0; j < length; ++j) {
                        const int slot = start + j < slots ? start + j : start + j - slots;
                        value += scores[j] * a.cache_v[U64(slot) * stride + kv + col];
                    }
                }
            }
            barrier();
        }
        if (has_column)
            out[col] = (value / denom) * (a.q_head_stride == a.dim ? 1.f : sigmoid(q[a.dim + col]));
    }
}

KERNEL void attend(Attention a, int slots) {
    attend_impl<block_width>(a, slots);
}

KERNEL __launch_bounds__(decode_threads) void attend_decode(Attention a, int slots) {
    attend_impl<decode_threads>(a, slots);
}

// Index has a 128-wide key and value per head. Only the matrix update needs
// time ordering. Normalize Q/K and compute gates for every position in parallel.
KERNEL void delta_prepare(Recurrent r) {
    SHARED float reduction[block_width / warp_width];
    const int h = block_x(), t = block_y(), width = r.heads * block_width;
    float *q = r.mixed + t * r.channels + h * block_width + thread();
    float *k = q + width;
    const float x = *q, y = *k;
    *q = x * reciprocal_sqrt((block_reduce<false>(x*x, reduction) + 1.e-6f) * block_width);
    *k = y * reciprocal_sqrt(block_reduce<false>(y*y, reduction) + 1.e-6f);
    if (thread() == 0) {
        const int i = t * r.heads + h;
        const float dt = r.alpha[i] + r.dt[h];
        const float softplus = max_f(dt, 0.f) + log_f(1.f + exp_f(-fabsf(dt)));
        r.alpha[i] = exp_f(r.a[h] * softplus);
        r.beta[i] = sigmoid(r.beta[i]);
    }
}

// Eight lanes own one state column. Keep its entries in registers across
// the whole prompt chunk, with a single state load and store per chunk.
KERNEL void delta_scan(Recurrent r) {
    constexpr int lanes = 8, steps = block_width / lanes;
    const int h = block_x(), width = r.heads * block_width;
    const int col = block_y() * steps + thread() / lanes;
    const int part = thread() % lanes;
    const int index = h * block_width + col;
    float *state = r.state + index * block_width + part;
    float mem[steps];
    #pragma unroll
    for (int j = 0; j < steps; ++j)
        mem[j] = control.pos == 0 ? 0.f : state[j * lanes];
    for (int t = 0; t < r.count; ++t) {
        const float *x = r.mixed + t * r.channels;
        const float *q = x + h * block_width + part;
        const float *k = q + width;
        const int i = t * r.heads + h;
        const float decay = r.alpha[i];
        float prediction = 0.f;
        #pragma unroll
        for (int j = 0; j < steps; ++j) prediction += mem[j] * k[j * lanes];
        #pragma unroll
        for (int n = lanes/2; n; n /= 2) prediction += warp_shuffle_xor(prediction, n);
        const float change = (x[2*width + index] - decay * prediction) * r.beta[i];
        float output = 0.f;
        #pragma unroll
        for (int j = 0; j < steps; ++j) {
            mem[j] = mem[j] * decay + k[j * lanes] * change;
            output += mem[j] * q[j * lanes];
        }
        #pragma unroll
        for (int n = lanes/2; n; n /= 2) output += warp_shuffle_xor(output, n);
        if (!part) r.out[t * width + index] = output;
    }
    #pragma unroll
    for (int j = 0; j < steps; ++j) state[j * lanes] = mem[j];
}

KERNEL void delta_norm(Recurrent r) {
    SHARED float reduction[block_width / warp_width];
    const int i = (block_y() * r.heads + block_x()) * block_width + thread();
    const float x = r.out[i];
    const float inv = reciprocal_sqrt(block_reduce<false>(x*x, reduction) / block_width + r.epsilon);
    r.out[i] = x * inv * r.norm[thread()] * silu(r.gate[i]);
}

struct Choice { float score; int index; };

// Publish just the per-block winners to mapped host memory. Preserve greedy
// tie order and ignore NaNs, as in the ordinary CPU scan.
KERNEL void select_token(const float *logits, int n, Choice *choices) {
    SHARED float reduction[block_width / warp_width];
    SHARED int winner;
    if (thread() == 0) winner = n;
    float peak = -__builtin_inff();
    int best = -1;
    for (int i = block_x() * block_width + thread(); i < n; i += gridDim.x * block_width) {
        const float score = logits[i];
        if (score > peak) {
            best = i;
            peak = score;
        }
    }
    const float high = block_reduce<true>(peak, reduction);
    if (best >= 0 && peak == high) atomicMin(&winner, best);
    barrier();
    if (thread() == 0)
        choices[block_x()] = {winner == n ? -__builtin_inff() : high, winner == n ? -1 : winner};
}
