// Shared by HIPRTC and the CUDA PTX generator in cuda/device.go.
#define DEVICE inline __attribute__((device, always_inline))
#define KERNEL extern "C" __attribute__((global))
#define SHARED __attribute__((shared))

using Byte = unsigned char;
using Half = unsigned short;
using U32 = unsigned int;
using U64 = unsigned long long;
constexpr int warp_width = 32;
constexpr int block_width = 128;
constexpr int prefill_batch = 16;

#ifdef __HIP__
// Each engine loads a private module. Graphs read the current batch at
// execution time instead of retaining the IDs and position from capture.
extern "C" {
__constant__ struct { int pos; int id[128]; } control;
}

DEVICE int thread() { return threadIdx.x; }
DEVICE int block_x() { return blockIdx.x; }
DEVICE int block_y() { return blockIdx.y; }
DEVICE int block_z() { return blockIdx.z; }
DEVICE void barrier() { __syncthreads(); }
DEVICE float exp_f(float x) { return expf(x); }
DEVICE float log_f(float x) { return logf(x); }
DEVICE float reciprocal_sqrt(float x) { return rsqrtf(x); }
DEVICE float round_angle(double angle) {
    const double turns = nearbyint(angle * 0.15915494309189533577);
    return float(angle - turns * 6.2831853071795864769);
}
DEVICE float cos_f(float angle) { return cosf(angle); }
DEVICE float sin_f(float angle) { return sinf(angle); }
DEVICE float half_to_float(Half x) { return float(__builtin_bit_cast(_Float16, x)); }
DEVICE float warp_shuffle_xor(float x, int lane_mask) {
#if __has_builtin(__builtin_amdgcn_wave_shuffle)
    // The XOR masks only address lanes within the same 32-lane group.
    const int lane = __lane_id() ^ lane_mask;
    return __builtin_bit_cast(float, __builtin_amdgcn_wave_shuffle(__builtin_bit_cast(int, x), lane));
#else
    return __shfl_xor(x, lane_mask, warp_width);
#endif
}
#else

DEVICE int thread() { int v; asm("mov.u32 %0, %%tid.x;" : "=r"(v)); return v; }
DEVICE int block_x() { int v; asm("mov.u32 %0, %%ctaid.x;" : "=r"(v)); return v; }
DEVICE int block_y() { int v; asm("mov.u32 %0, %%ctaid.y;" : "=r"(v)); return v; }
DEVICE int block_z() { int v; asm("mov.u32 %0, %%ctaid.z;" : "=r"(v)); return v; }
DEVICE void barrier() { asm volatile("bar.sync 0;" ::: "memory"); }

DEVICE float exp_f(float x) {
    float out;
    asm("ex2.approx.f32 %0, %1;" : "=f"(out) : "f"(x * 1.4426950409f));
    return out;
}
DEVICE float log_f(float x) {
    float out;
    asm("lg2.approx.f32 %0, %1;" : "=f"(out) : "f"(x));
    return out * 0.69314718056f;
}
DEVICE float reciprocal_sqrt(float x) {
    float out;
    asm("rsqrt.approx.f32 %0, %1;" : "=f"(out) : "f"(x));
    return out;
}
DEVICE float round_angle(double angle) {
    double turns;
    asm("cvt.rni.f64.f64 %0, %1;" : "=d"(turns) : "d"(angle * 0.15915494309189533577));
    return float(angle - turns * 6.2831853071795864769);
}
DEVICE float cos_f(float angle) {
    float out;
    asm("cos.approx.f32 %0, %1;" : "=f"(out) : "f"(angle));
    return out;
}
DEVICE float sin_f(float angle) {
    float out;
    asm("sin.approx.f32 %0, %1;" : "=f"(out) : "f"(angle));
    return out;
}
DEVICE float half_to_float(Half x) {
    float out;
    asm("cvt.f32.f16 %0, %1;" : "=f"(out) : "h"(x));
    return out;
}
DEVICE float warp_shuffle_xor(float x, int lane_mask) {
    U32 bits;
    asm("shfl.sync.bfly.b32 %0, %1, %2, 31, 0xffffffff;"
        : "=r"(bits) : "r"(__builtin_bit_cast(U32, x)), "r"(lane_mask));
    return __builtin_bit_cast(float, bits);
}
#endif

DEVICE int max_i(int a, int b) { return a > b ? a : b; }
DEVICE int min_i(int a, int b) { return a < b ? a : b; }
DEVICE float max_f(float a, float b) { return a > b ? a : b; }
DEVICE float sigmoid(float x) { return 1.f / (1.f + exp_f(-x)); }
DEVICE float silu(float x) { return x * sigmoid(x); }
DEVICE float read_half(const Byte *ptr) {
    return half_to_float(*reinterpret_cast<const Half *>(ptr));
}

template <bool maximum>
DEVICE float warp_reduce(float x) {
    #pragma unroll
    for (int step = warp_width / 2; step > 0; step /= 2) {
        const float y = warp_shuffle_xor(x, step);
        x = maximum ? max_f(x, y) : x + y;
    }
    return x;
}
template <bool maximum>
DEVICE float block_reduce(float x, float *partials) {
    constexpr float lowest = -3.402823466e38f;
    const int t = thread();
    x = warp_reduce<maximum>(x);
    if ((t % warp_width) == 0) partials[t / warp_width] = x;
    barrier();
#ifdef __HIP__
    // Four wave totals fit in one shared load. Replicate the final two
    // reduction steps across all waves instead of synchronizing twice.
    const float a = maximum ? max_f(partials[0], partials[2]) : partials[0] + partials[2];
    const float b = maximum ? max_f(partials[1], partials[3]) : partials[1] + partials[3];
    const float result = maximum ? max_f(a, b) : a + b;
#else
    if (t < warp_width) {
        const float value = t < block_width / warp_width
                              ? partials[t] : (maximum ? lowest : 0.f);
        const float reduced = warp_reduce<maximum>(value);
        if (t == 0) partials[0] = reduced;
    }
    barrier();
    const float result = partials[0];
#endif
    barrier();
    return result;
}

enum WeightKind {
    F32, F16, BF16, Int8, Int4, Q2K, Q3K, Q4K, Q5K, Q6K,
};
struct Matrix {
    const Byte *values;
    const Byte *scales;
    int cols, rows, kind, group_shift;
};

DEVICE float k_weight(const Byte *row, int col, int kind) {
    const int block = col / 256, j = col % 256;
    const int sub32 = j / 32, lane = j % 32;
    const int half = sub32 / 4, quarter = sub32 % 4;
    switch (kind) {
    case Q2K: {
        const Byte *p = row + block * 84;
        const int scale = p[j / 16];
        const int code = (p[16 + half * 32 + lane] >> (2 * quarter)) & 3;
        return read_half(p + 80) * (scale & 15) * code
             - read_half(p + 82) * (scale >> 4);
    }
    case Q3K: {
        const Byte *p = row + block * 110;
        const int group = j / 16;
        const int low = (p[96 + group % 8] >> (4 * (group / 8))) & 15;
        const int high = (p[104 + group % 4] >> (2 * (group / 4))) & 3;
        const int scale = (low | (high << 4)) - 32;
        const int code = (p[32 + half * 32 + lane] >> (2 * quarter)) & 3;
        const int sign = (p[lane] & (1 << sub32)) ? 0 : -4;
        return read_half(p + 108) * scale * (code + sign);
    }
    case Q4K:
    case Q5K: {
        const bool five = kind == Q5K;
        const Byte *p = row + block * (five ? 176 : 144);
        const Byte *s = p + 4;
        int scale, offset;
        if (sub32 < 4) {
            scale = s[sub32] & 63;
            offset = s[sub32 + 4] & 63;
        } else {
            scale = (s[sub32 + 4] & 15) | ((s[sub32 - 4] >> 6) << 4);
            offset = (s[sub32 + 4] >> 4) | ((s[sub32] >> 6) << 4);
        }
        const int i = (sub32 / 2) * 32 + lane;
        int q = (p[(five ? 48 : 16) + i] >> ((sub32 % 2) * 4)) & 15;
        if (five) q |= ((p[16 + lane] >> sub32) & 1) << 4;
        return read_half(p) * scale * q - read_half(p + 2) * offset;
    }
    default: { // Q6_K
        const Byte *p = row + block * 210;
        const int low = (p[half * 64 + (quarter % 2) * 32 + lane]
                         >> (4 * (quarter / 2))) & 15;
        const int high = (p[128 + half * 32 + lane] >> (2 * quarter)) & 3;
        const int scale = static_cast<signed char>(p[192 + j / 16]);
        return read_half(p + 208) * scale * ((low | (high << 4)) - 32);
    }
    }
}

DEVICE int row_bytes(const Matrix &weight) {
    switch (weight.kind) {
    case F32: return weight.cols * 4;
    case F16:
    case BF16: return weight.cols * 2;
    case Int8: return weight.cols;
    case Int4: return (weight.cols + 1) / 2;
    case Q2K: return (weight.cols / 256) * 84;
    case Q3K: return (weight.cols / 256) * 110;
    case Q4K: return (weight.cols / 256) * 144;
    case Q5K: return (weight.cols / 256) * 176;
    default: return (weight.cols / 256) * 210;
    }
}

DEVICE float weight_value(const Matrix &weight, const Byte *row, int i, int col) {
    switch (weight.kind) {
    case F32:
        return reinterpret_cast<const float *>(row)[col];
    case F16:
        return read_half(row + 2 * col);
    case BF16:
        return __builtin_bit_cast(float, U32(reinterpret_cast<const Half *>(row)[col]) << 16);
    case Int8:
        return reinterpret_cast<const signed char *>(row)[col]
             * reinterpret_cast<const float *>(weight.scales)[i];
    case Int4: {
        const int q = (row[col / 2] >> (4 * (col % 2))) & 15;
        const int groups = (weight.cols + (1 << weight.group_shift) - 1) >> weight.group_shift;
        const int group = i * groups + (col >> weight.group_shift);
        return (q - 8) * read_half(weight.scales + 2 * group);
    }
    default:
        return k_weight(row, col, weight.kind);
    }
}

struct Tokens { int id[prefill_batch]; };

KERNEL void embed(Matrix weight, Tokens tokens, float *out) {
    const int t = block_y(), col = block_x() * block_width + thread();
    if (col >= weight.cols) return;
#ifdef __HIP__
    const int id = control.id[t];
#else
    const int id = tokens.id[t];
#endif
    const Byte *row = weight.values + U64(id) * row_bytes(weight);
    out[t * weight.cols + col] = weight_value(weight, row, id, col);
}

#ifndef __HIP__
// A warp owns an output row, with consecutive lanes reading consecutive weights.
KERNEL void project(Matrix weight, const float *input, int input_stride,
                    const float *bias, float *out, int out_stride) {
    const int row = block_x() * (block_width / warp_width) + thread() / warp_width;
    if (row >= weight.rows) return;
    const int t = block_y();
    const int lane = thread() % warp_width;
    const Byte *data = weight.values + U64(row) * row_bytes(weight);
    const float *x = input + t * input_stride;
    float sum = 0.f;
    for (int j = lane; j < weight.cols; j += warp_width) {
        sum += x[j] * weight_value(weight, data, row, j);
    }
    sum = warp_reduce<false>(sum);
    if (lane == 0) out[t * out_stride + row] = sum + (bias ? bias[row] : 0.f);
}
#endif

KERNEL void rms_norm(const float *in, const float *weight, float *out, int width, float eps) {
    SHARED float reduction[block_width / warp_width];
    const float *row = in + block_x() * width;
    float sum = 0.f;
    for (int j = thread(); j < width; j += block_width) sum += row[j] * row[j];
    const float scale = reciprocal_sqrt(block_reduce<false>(sum, reduction) / width + eps);
    float *dst = out + block_x() * width;
    for (int j = thread(); j < width; j += block_width) dst[j] = row[j] * scale * weight[j];
}

struct Attention {
    float *q;
    const float *k, *v;
    float *cache_k, *cache_v, *scores, *out;
    int stride, q_head_stride, heads, kv_heads, dim, capacity, position, score_stride;
};

#ifdef __HIP__
// The ring reserves the previous window plus the current chunk, so all keys
// and values can be stored before attention without evicting a live entry.
KERNEL void key_query_norm_rope(Attention a, const float *qnorm, const float *knorm,
                                const float *inv_freq, int half_rotary,
                                float eps, float rope_scale, int slots) {
    const int width = a.dim, position = control.pos;
    const bool key = block_x() >= a.heads;
    const int col = key ? (block_x() - a.heads) * width : block_x() * a.q_head_stride;
    const int from = block_y() * a.stride + col;
    const float *head = (key ? a.k : a.q) + from;
    const float *norm = key ? knorm : qnorm;
    const int slot = (position + block_y()) % slots;
    const U64 to = U64(slot) * a.kv_heads * width + col;
    float *dst = key ? a.cache_k + to : a.q + from;
    if (key) {
        for (int j = thread(); j < width; j += block_width) a.cache_v[to + j] = a.v[from + j];
    }
#else
KERNEL void key_query_norm_rope(float *data, int token_stride, int head_stride, int width,
                                const float *norm, const float *inv_freq, int half_rotary,
                                int position, float eps, float rope_scale) {
    float *head = data + block_y() * token_stride + block_x() * head_stride;
    float *dst = head;
#endif
    SHARED float reduction[block_width / warp_width];
    float scale = 1.f;
    if (norm) {
        float sum = 0.f;
        for (int j = thread(); j < width; j += block_width) sum += head[j] * head[j];
        scale = reciprocal_sqrt(block_reduce<false>(sum, reduction) / width + eps);
    }
    for (int j = thread(); j < half_rotary; j += block_width) {
        const int k = j + half_rotary;
        const float angle = round_angle(double(float(position + block_y()) * inv_freq[j]));
        const float cosine = cos_f(angle) * rope_scale, sine = sin_f(angle) * rope_scale;
        const float a = head[j] * scale * (norm ? norm[j] : 1.f);
        const float b = head[k] * scale * (norm ? norm[k] : 1.f);
        dst[j] = a * cosine - b * sine;
        dst[k] = b * cosine + a * sine;
    }
    if (norm) {
        for (int j = 2 * half_rotary + thread(); j < width; j += block_width) {
            const float multiplier = scale * norm[j];
            dst[j] = head[j] * multiplier;
        }
#ifdef __HIP__
    } else if (key) {
        for (int j = 2 * half_rotary + thread(); j < width; j += block_width) dst[j] = head[j];
#endif
    }
}

#ifndef __HIP__
DEVICE const float *attention_source(const float *current, const float *cache,
                                     const Attention &a, int pos, int kv_offset) {
    if (pos >= a.position) return current + (pos - a.position) * a.stride + kv_offset;
    return cache + U64(pos % a.capacity) * (a.dim * a.kv_heads) + kv_offset;
}

KERNEL void attention_scores(Attention a) {
    const int token = block_z(), head = block_y(), pos = a.position + token;
    const int first = max_i(0, pos + 1 - a.capacity);
    const int j = block_x() * (block_width / warp_width) + thread() / warp_width;
    if (j > pos - first) return;
    const int kv = head / (a.heads / a.kv_heads) * a.dim;
    const float *q = a.q + token * a.stride + head * a.q_head_stride;
    const float *k = attention_source(a.k, a.cache_k, a, first + j, kv);
    const int lane = thread() % warp_width;
    float sum = 0.f;
    for (int i = lane; i < a.dim; i += warp_width) sum += q[i] * k[i];
    sum = warp_reduce<false>(sum);
    if (lane == 0) a.scores[(token * a.heads + head) * a.score_stride + j]
                       = sum * reciprocal_sqrt(a.dim);
}

KERNEL void attend(Attention a) {
    SHARED float reduction[block_width / warp_width];
    const int token = block_y(), head = block_x(), pos = a.position + token;
    const int first = max_i(0, pos + 1 - a.capacity), len = pos + 1 - first;
    float *scores = a.scores + (token * a.heads + head) * a.score_stride;
    float peak = -3.402823466e38f;
    for (int j = thread(); j < len; j += block_width) peak = max_f(peak, scores[j]);
    peak = block_reduce<true>(peak, reduction);
    float sum = 0.f;
    for (int j = thread(); j < len; j += block_width) {
        const float p = exp_f(scores[j] - peak);
        scores[j] = p;
        sum += p;
    }
    sum = block_reduce<false>(sum, reduction);
    const int kv = head / (a.heads / a.kv_heads) * a.dim;
    float *out = a.out + (token * a.heads + head) * a.dim;
    const float *gate = a.q + token * a.stride + head * a.q_head_stride + a.dim;
    for (int col = thread(); col < a.dim; col += block_width) {
        float dot = 0.f;
        for (int j = 0; j < len; ++j) {
            const float *v = attention_source(a.v, a.cache_v, a, first + j, kv);
            dot += scores[j] * v[col];
        }
        out[col] = (dot / sum) * (a.q_head_stride == a.dim ? 1.f : sigmoid(gate[col]));
    }
}

// Append only after all attention queries have read the previous sliding window.
KERNEL void store_kv(Attention a, int batch) {
    const int token = max_i(batch - a.capacity, 0) + block_y();
    const int col = block_x() * block_width + thread();
    const int width = a.kv_heads * a.dim;
    if (col >= width) return;
    const int slot = (a.position + token) % a.capacity;
    a.cache_k[U64(slot) * width + col] = a.k[token * a.stride + col];
    a.cache_v[U64(slot) * width + col] = a.v[token * a.stride + col];
}

KERNEL void add_residual(float *x, const float *sublayer, int size) {
    const int i = block_x() * block_width + thread();
    if (i < size) x[i] += sublayer[i];
}

#endif

KERNEL void swiglu(float *gate, const float *up, int width, int stride) {
    const int i = block_x() * block_width + thread();
    if (i >= width) return;
    const int j = block_y() * stride + i;
    gate[j] = silu(gate[j]) * up[j];
}

struct Recurrent {
    const float *qkv, *conv, *gate;
    float *alpha, *beta;
    const float *a, *dt, *norm;
    float *history, *state, *mixed, *out;
    int channels, dim, heads, key_heads, taps, position, count;
    float epsilon;
};

KERNEL void conv_silu(Recurrent r) {
#ifdef __HIP__
    r.position = control.pos;
#endif
    const int col = block_x() * block_width + thread(), token = block_y();
    if (col >= r.channels) return;
    float sum = 0.f;
    for (int tap = 0; tap < r.taps; ++tap) {
        const int p = r.position + token + tap - (r.taps - 1);
        if (p < 0) continue;
        const float x = p >= r.position
            ? r.qkv[(p - r.position) * r.channels + col]
            : r.history[(p % (r.taps - 1)) * r.channels + col];
        sum += r.conv[col * r.taps + tap] * x;
    }
    r.mixed[token * r.channels + col] = silu(sum);
}

KERNEL void store_conv_history(Recurrent r) {
#ifdef __HIP__
    r.position = control.pos;
#endif
    const int col = block_x() * block_width + thread();
    const int token = block_y() + max_i(r.count - (r.taps - 1), 0);
    if (col >= r.channels) return;
    const int i = ((r.position + token) % (r.taps - 1)) * r.channels + col;
    r.history[i] = r.qkv[token * r.channels + col];
}

// Each block advances one Gated DeltaNet head in time order. State columns
// belong to the same lane on every step, so only RMS/L2 reductions synchronize.
KERNEL void gated_delta(Recurrent r) {
#ifdef __HIP__
    r.position = control.pos;
#endif
    SHARED float reduction[block_width / warp_width];
    const int h = block_x(), col = thread(), width = r.dim;
    const int key_head = h / (r.heads / r.key_heads), key_width = r.key_heads * width;
    const int value_width = r.heads * width;
    float *state = r.state + h * width * width;
    for (int token = 0; token < r.count; ++token) {
        const float *q = r.mixed + token * r.channels + key_head * width;
        const float *k = q + key_width;
        const float *v = r.mixed + token * r.channels + 2 * key_width + h * width;
        const float q_col = col < width ? q[col] : 0.f;
        const float k_col = col < width ? k[col] : 0.f;
        const float inv_q = reciprocal_sqrt((block_reduce<false>(q_col * q_col, reduction) + 1.e-6f) * width);
        const float inv_k = reciprocal_sqrt(block_reduce<false>(k_col * k_col, reduction) + 1.e-6f);
        float out = 0.f;
        if (col < width) {
            const int t = token * r.heads + h;
            const float dt = r.alpha[t] + r.dt[h];
            const float abs_dt = dt < 0.f ? -dt : dt;
            const float softplus = max_f(dt, 0.f) + log_f(1.f + exp_f(-abs_dt));
            const float decay = exp_f(r.a[h] * softplus);
            const bool reset = token + r.position == 0;
            float prediction = 0.f;
            if (!reset) {
                for (int i = 0; i < width; ++i) prediction += state[i * width + col] * k[i];
                prediction *= decay * inv_k;
            }
            const float delta = (v[col] - prediction) * sigmoid(r.beta[t]);
            for (int i = 0; i < width; ++i) {
                const int index = i * width + col;
                const float prev = reset ? 0.f : (decay * state[index]);
                const float value = prev + (delta * inv_k) * k[i];
                state[index] = value;
                out += value * q[i];
            }
            out *= inv_q;
        }
        const float inv_output = reciprocal_sqrt(block_reduce<false>(out * out, reduction) / width + r.epsilon);
        if (col < width) {
            const int i = token * value_width + h * width + col;
            r.out[i] = out * inv_output * r.norm[col] * silu(r.gate[i]);
        }
    }
}
