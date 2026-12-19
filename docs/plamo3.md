# PLaMo 3 Translate integration

Built with PLaMo.

Yakuori runs PLaMo 3 Translate locally with a native Go decoder. The CPU,
AMD Vulkan, ROCm and CUDA builds share the tokenizer, PFML prompt, model loader and
greedy policy. The local engine has no Python service or external inference
executable. The OpenAI backend stays separate.

## Real model runs

Start with 0.8B for new translations. All four sizes in the
[official PFN collection](https://huggingface.co/collections/pfnet/plamo-3-translate)
use the same interface. These are the single-file GGUF choices exercised on
Linux/amd64 with a Ryzen 7 9700X and a Radeon RX 9070 XT.

| Translate size | Tested GGUF | File size | RX 9070 XT Vulkan warm generation |
|---|---|---:|---:|
| [0.8B](https://huggingface.co/pfnet/plamo-3-translate-0.8b-GGUF) | Q4_K_M | 0.57 GB | 38.0 ms |
| [2B](https://huggingface.co/pfnet/plamo-3-translate-2b-GGUF) | Q4_K_M | 1.81 GB | 80.8 ms |
| [8B](https://huggingface.co/pfnet/plamo-3-translate-8b-GGUF) | Q4_K_M | 5.28 GB | 187.1 ms |
| [31B](https://huggingface.co/pfnet/plamo-3-translate-31b-GGUF) | Q2_K | 12.61 GB | 677.2 ms |

The times are averages of ten English-to-Japanese generations of the meeting
sentence below, with 26 prompt and seven output tokens. Each iteration starts
a new sequence. They exclude model load, tokenization, TM and publication.
Both directions stopped with nonempty output on CPU and Vulkan. The CLI
also imported each GGUF and reused both translations from SQLite without a
second generation. Wording can vary by size, quantization and backend.

The original 0.8B BF16 checkpoint also ran on both backends. Its Vulkan warm
generation took 29.5 ms with int4 projections. A local comparison with the
v0.27.0 fork on the same input took 83.1 ms with cross-request KV reuse
disabled and 30.0 ms with that fork's default repeated-prompt reuse. These
short examples do not measure document throughput or human translation quality.

31B shares its embedding and output weights. Use Q2_K on this 16 GB card
and allow extra memory for KV, temporary tensors and other applications.
The 19.53 GB Q4_K_M file alone exceeds this GPU's VRAM. Explicit GPU
selection fails if resident allocation is unavailable. There is no CPU fallback.
For higher precision on this card, choose a smaller model.

### Vulkan and ROCm

#### Sustained generation on ROCm v3

On a Radeon RX 9070 XT with a Ryzen 7 9700X (CachyOS Linux/amd64,
Go 1.27.5, ROCm 10.2, HIP 7.17), the v3 kernels reduced warm
English-to-Japanese generation time by 38.6% on the long 0.8B example
and 31.6% on 2B. Most of the improvement came after the first prediction.
On the 26-token 0.8B prompt, time to the first token went from
5.70 to 5.85 ms. Both models used Q4_K_M GGUF with FP32 accumulation
and KV storage.

| Model | Input / output tokens | v2 p50 / p95 (ms) | v3 p50 / p95 (ms) | First token p50, v2 → v3 (ms) | Decode p50, v2 → v3 (tokens/s) |
|---|---:|---:|---:|---:|---:|
| 0.8B | 26 / 7 | 19.05 / 22.63 | 16.46 / 19.21 | 5.70 → 5.85 | 522.5 → 658.3 |
| 0.8B | 117 / 128 | 263.91 / 264.64 | 187.46 / 187.62 | 14.69 → 14.32 | 513.8 → 739.3 |
| 0.8B | 266 / 287 | 708.23 / 710.22 | 435.19 / 435.49 | 35.01 → 33.81 | 426.5 → 715.1 |
| 2B | 26 / 7 | 48.69 / 55.92 | 40.46 / 46.92 | 15.87 → 15.39 | 212.2 → 278.4 |
| 2B | 117 / 124 | 682.05 / 683.28 | 508.89 / 509.79 | 64.13 → 63.06 | 200.7 → 278.2 |
| 2B | 266 / 294 | 1787.82 / 1791.15 | 1222.57 / 1223.15 | 143.78 → 139.94 | 178.8 → 271.6 |

The comparison ran v2 (`86eb7f1`), v3, then v2 again. Each run measured
20 fresh generations per input after two warmups. The v2 columns pool the
two baseline runs. p95 uses nearest rank. Each generation started at
position zero with the same prompt IDs, stop IDs and 512-token limit.
Timing covered prefill through detokenization and excluded loading, prompt
tokenization, translation memory and publication. Decode rate counts the
intervals between the first and last output tokens. Both versions returned
identical token sequences and text on these inputs and an 83-token
Japanese-to-English example.

Short runs are sensitive to GPU warmup. In a separate comparison with
42 warmups and 100 measured generations per run, median time on the
26-token input went from 16.44 to 14.16 ms on 0.8B and from 48.76 to
40.54 ms on 2B.

These timings measure the inference engine. The 266-token prompt contains
1,504 source bytes, exceeding the [980-byte input limit for a single
`text-v1` file](foundation.md#current-cli--error-contract). The separate CLI
check used two files split at a sentence boundary.

The `decode-long` benchmark uses 256 fixed input IDs and measures 256 greedy
steps after the first prediction, with no stop IDs. We ran three sets of
three iterations. Median throughput rose from 430.7 to 718.8 tokens/s on
0.8B and from 180.9 to 272.9 tokens/s on 2B. Set `YAKUORI_PLAMO_MODEL` to
each GGUF in turn.

```sh
CGO_ENABLED=0 GOTOOLCHAIN=local go test -tags rocm ./internal/inference/native/rocm \
  -run '^$' -bench '^BenchmarkResidentForward$/^decode-long$' -benchtime=3x -count=3
```

The `yakuori/rocm-v3` pin gives the updated kernels a distinct translation
profile. The prefill chunk remains 128 tokens. Existing v2 translation
memory entries stay under their original profile.

#### Earlier 0.8B comparison with ROCm v2

The optimized ROCm engine cut warm generation time by 48–49% on a Radeon
RX 9070 XT (Ryzen 7 9700X, Linux/amd64, Go 1.27.5, HIP 7.17). The Vulkan
driver was RADV GFX1201, which reported a non-conformant test build. All
three measurements used the same machine, inputs and local model files.
The original ROCm binary was built before the optimization.

| PLaMo 3 Translate 0.8B | Original ROCm | Vulkan (`webgpu`) | Optimized ROCm (`rocm`) | Time saved vs Vulkan |
|---|---:|---:|---:|---:|
| GGUF Q4_K_M | 38.35 ms | 26.24 ms | 19.92 ms | 24.1% |
| BF16 with int4 projections | 36.80 ms | 23.53 ms | 18.62 ms | 20.9% |

Each time is the median of five 50-iteration averages after warmup.
The English-to-Japanese meeting example uses 26 prompt and seven output
tokens, a 4096-token context, FP32 accumulation and KV, and a fresh sequence.
The benchmark excludes loading, tokenization, TM and publication. Go heap
allocations per ROCm generation fell from about 42,288 to 109.

Run length matters. Repeating the earlier three sets of ten generations
gave 51.50 / 34.77 / 23.59 ms for GGUF and 48.97 / 27.95 / 21.24 ms for
BF16 in the same column order. In separate processes with driver caches
already populated, opening the GGUF once took 509 ms on Vulkan and 532 ms
on ROCm. Opening the BF16 bundle took 1.57 s and 1.59 s respectively.
Those single observations include the private snapshot and driver setup.
Uncached HIPRTC compilation can add startup time.

#### Input processing and decoding

Each fixed-ID forward pass in the v2 comparison starts at position zero
and reads all logits back to the host. Numbers are medians of three
20-iteration averages.

| Model | Input tokens | Original ROCm | Vulkan | Optimized ROCm |
|---|---:|---:|---:|---:|
| GGUF Q4_K_M | 1 | 3.39 ms | 2.10 ms | 2.12 ms |
| | 26 | 16.18 ms | 6.83 ms | 5.14 ms |
| | 128 | 69.33 ms | 28.75 ms | 16.58 ms |
| | 512 | — | 139.60 ms | 71.85 ms |
| BF16 with int4 projections | 1 | 3.39 ms | 2.17 ms | 1.86 ms |
| | 26 | 14.12 ms | 5.91 ms | 4.67 ms |
| | 128 | 59.64 ms | 24.24 ms | 14.49 ms |
| | 512 | — | 121.87 ms | 63.86 ms |

Vulkan had a small lead on the one-token GGUF pass. In continuous
generation, ROCm selected tokens about 1.6 times as fast on both formats.
The decode benchmark times 32 greedy steps after the first prediction from
128 fixed input IDs. Stop IDs are omitted to hold the step count fixed.
The original benchmark did not include this case or the 512-token input.

| Model | Vulkan | Optimized ROCm |
|---|---:|---:|
| GGUF Q4_K_M | 327.4 tokens/s | 523.6 tokens/s |
| BF16 with int4 projections | 346.1 tokens/s | 550.8 tokens/s |

ROCm records HIP graphs for batches of up to 128 tokens. It reuses commands
while supplying the current token IDs and position on each submission.
Greedy generation transfers per-workgroup winners instead of all logits.
The `yakuori/rocm-v2` pin and 128-token prefill chunk distinguished this
translation profile from the original ROCm profile.

For each model format, both backends returned the same text on the English
and Japanese meeting examples. After 131 fixed input IDs, the maximum absolute
difference across 107,520 logits was below 0.000053 for both formats. These
observations do not establish equivalence on arbitrary inputs or translation
quality. This earlier comparison covered only the two 0.8B formats.

#### Reproduce the comparison

Set `YAKUORI_PLAMO_MODEL` to a local Q4_K_M GGUF file or BF16 checkpoint
directory. Run each backend separately on an otherwise idle GPU.

```sh
export CGO_ENABLED=0 GOTOOLCHAIN=local
for backend in webgpu rocm; do
  YAKUORI_PLAMO_BACKEND="$backend" go test -tags gpu,rocm ./internal/inference/native \
    -run '^$' -bench '^BenchmarkPlamoTranslate$' -benchtime=50x -count=5 -benchmem
done
go test -p 1 -tags gpu,rocm ./internal/inference/native/vulkan ./internal/inference/native/rocm \
  -run '^$' -bench '^BenchmarkResidentForward$' -benchtime=20x -count=3 -benchmem
go test -tags gpu,rocm ./internal/inference/native/rocm \
  -run '^Test(ResidentForward|ResidentForwardSplit|VulkanLogits)$' -count=1 -v
```

## Get and select the model

Read the agreement distributed with the checkpoint before acquiring or using it.
This repository retains the [original English agreement](../licenses/plamo-community/LICENSE)
and the [December edition](../licenses/plamo-community/LICENSE-2026-12).
Consult the applicable terms for commercial registration, eligibility,
distribution, attribution and model outputs. Yakuori's MIT license does not
cover the model.

For the original single-file BF16 checkpoint, use a local-directory download
and import the directory. No model Python code is executed.

```sh
hf download pfnet/plamo-3-translate-0.8b \
  --revision cc8e88169807d5a272e8ff06db12eb0129b67f81 \
  --local-dir ./models/plamo-3-translate-0.8b
CGO_ENABLED=0 GOTOOLCHAIN=local go build -o yakuori ./cmd/yakuori
./yakuori models import --id plamo3-08b ./models/plamo-3-translate-0.8b
./yakuori models use plamo3-08b
./yakuori models verify plamo3-08b
./yakuori doctor --check-model --backend cpu
```

For GGUF, import the actual file. The following example selects the 2B model
and checks the AMD path with the existing `webgpu` CLI selector.

```sh
hf download pfnet/plamo-3-translate-2b-GGUF plamo-3-translate-2b-Q4_K_M.gguf \
  --revision 784723518cc5a92bdca184a79b4b9934c9543b2d --local-dir ./models
CGO_ENABLED=0 GOTOOLCHAIN=local go build -tags gpu -o yakuori-gpu ./cmd/yakuori
./yakuori-gpu models import --id plamo3-2b ./models/plamo-3-translate-2b-Q4_K_M.gguf
./yakuori-gpu models use plamo3-2b
./yakuori-gpu doctor --check-model --backend webgpu
```

Use Go 1.27.3. See the [AMD prerequisites](../README.md#amd-gpuでの実行).
Yakuori does not acquire a model during inference. `models pull` is still
GGUF-only. Import validates on CPU, preserves the source and never selects or
overwrites an existing ID.

Directory imports require regular files `config.json`, `generation_config.json`,
`tokenizer_config.json`, `tokenizer.jsonl`, `chat_template.jinja` and `LICENSE/en`.
Weights can be one `model.safetensors` below 8 GiB or a
`model.safetensors.index.json` with consecutive `model-00001-of-000NN.safetensors`
shards. The official 2B, 8B and 31B directories have 2, 4 and 14 shards.
Symlinks are rejected. Import uses the official BF16 layout. The larger BF16
weights were not downloaded for this run. The shard and tied-head tests use
small synthetic tensors. FP8, W4A16, W4AFP8, NVFP4 and MLX checkpoints are
outside this loader's scope.

## Translate

```sh
./yakuori translate --source-language en --target-language ja \
  --game sample --artifact meeting-en --backend cpu ./meeting-en.txt
./yakuori-gpu translate --source-language ja --target-language en \
  --game sample --artifact meeting-ja --backend webgpu ./meeting-ja.txt
```

`English` and `Japanese` become `en` and `ja`. Current PFN templates normalize
`ja(easy)` to `ja-easy`. The original template preserves its older spelling.
The renderer preserves source whitespace, rejects reserved `<|plamo:` markers
in user text and glossary entries and encodes a single BOS. The same model
is used by `localize --format text` and `localize --format w3strings`. Existing
format restrictions and output validation still apply.

Normal builds support translation and glossary fields in PFML. See the
[pinned PFML context experiment](evidence/pfml-context-145.md) for a
separate research build using the official reference field on one 0.8B GGUF.
`context build --infer` still requires ChatML.
[Model-free Context Pack extraction](context-pack-v1.md#下書きの生成) remains available.

## Model identity and storage

Directory imports retain the `YAKPLM3\n` uncompressed USTAR format. The original
seven-entry bundle is byte-compatible. A sharded bundle stores the index and
only its ordered weight shards after the six metadata files. A GGUF import
keeps the raw file. Both use the existing private registry path `model.gguf`
and snapshot digest verification. Temporary copies are removed after loading.
For a BF16 directory, allow room for the source, managed bundle, private
snapshot and extracted weights during import. For a GGUF, allow room for
the source, managed file and snapshot.

The loader converts original BF16 projections to 32-value int4 groups and
embedding/output tables to int8. It retains GGUF K blocks, including mixed
types, and reports the PLaMo feed-forward projection type in `compute_quant`.
The runtime version, tokenizer, template, backend and model identity all
participate in the translation profile. A new profile will not reuse entries
generated by the previous engine. No migration occurs.

The original 0.8B fixture remains pinned for the exact CPU regression.

| Pinned material | SHA-256 |
|---|---|
| Original `model.safetensors`, 1,780,709,128 bytes | `7c9f0066d166c075bdbe83ada3d444e08bd7a6ee3f345f47a1f3c442aa6898c5` |
| Official `chat_template.jinja` | `cd49e7e0dfa8ec847c163db88dfca89b280dddbb73ddc60ba38c62a420eaced2` |
| English Community License | `d9979039b8f1a96fa81e1be61c4550d06f8542b25119e3f765c7c011a68597fb` |
| Registered bundle, 1,784,258,568 bytes | `4424589269e3d738abb3984dd37183280013b783fcd96f01ce62eebe96bdef13` |

## Validation record

The following outputs are generated by PLaMo 3 Translate 0.8B, CPU int4,
fixed greedy policy; they are synthetic smoke examples, not a quality benchmark:

| Direction | Source | Model output |
|---|---|---|
| en → ja | The meeting has been moved to next Monday. | 会議は来週の月曜日に変更になりました。 |
| ja → en | 会議は来週の月曜日に変更されました。 | The meeting has been moved to next Monday. |

The tagged test imports and selects the real model, parses `translate` arguments,
opens the production engine, constructs its canonical profile and executes Core
with the real SQLite TM. Each direction runs twice: the first has one Generate
call and accepted kind `generated`; the second has zero Generate calls and
accepted kind `tm`. Both commit TM and produce the same expected bytes.

```sh
YAKUORI_PLAMO_MODEL_DIR=/absolute/path/to/plamo-3-translate-0.8b \
CGO_ENABLED=0 GOTOOLCHAIN=local \
go test -count=1 -tags cpusmoke ./internal/cli -run '^TestPlamoCPUCLI$' -v
```

To run the real GGUF CLI/TM check, replace the path with an actual file.
The test creates an isolated registry and imports a private copy. Set
`TMPDIR` to a filesystem with enough free space for the model and snapshot.

```sh
export YAKUORI_PLAMO_MODEL=/absolute/path/to/plamo-3-translate-2b-Q4_K_M.gguf
export CGO_ENABLED=0 GOTOOLCHAIN=local
go test -count=1 -tags cpusmoke,gpu ./internal/cli -run '^TestPlamoVulkanCLI$' -v
go test -count=1 -tags cpusmoke,rocm ./internal/cli -run '^TestPlamoROCmCLI$' -v
YAKUORI_PLAMO_BACKEND=webgpu go test -count=1 -tags gpu ./internal/inference/native \
  -run '^TestPlamoTranslate$' -bench '^BenchmarkPlamoTranslate$' -benchtime=10x -v
```

The numerical checks use PFN reference logits, greedy tokens and 217 tokenizer
examples when supplied locally. The tagged GPU tests compare small in-memory
models with CPU logits across prompt chunks, ring wrap, continuation and reset.
The CUDA build requires `-tags cuda` and an NVIDIA driver. CUDA compilation and
driver-unavailable behavior were checked here. Real CUDA execution remains
unverified.

The [0.8B Q4_K_M W3 measurements](evidence/acceptance/plamo-08b-webgpu-2026-12-19.md)
cover three separate glossary conditions on AMD Vulkan and a direct CPU
regression with the same 56 entries. The hardware and model pins are in the report.

The Vulkan W3 run with 0.8B BF16 and the separate Index-Translate-2B
Q4_K_M regression each passed all 56 units in the three approved fixtures,
including separate TM reuse and independent file reads. These checks
establish structural acceptance. Human translation review is separate.

The [earlier CPU evidence](evidence/plamo3/README.md) records the previous
engine and its environment. It is retained for historical comparison.
