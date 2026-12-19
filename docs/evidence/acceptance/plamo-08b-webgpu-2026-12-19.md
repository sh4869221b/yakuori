# W3 on PLaMo 3 Translate 0.8B Q4_K_M and RX 9070 XT

On 2026-12-19 all three independent runs passed structural validation, publication, TM checks, resource measurement and independent reads. Each run covered the same 49 licensed MOD entries and seven project-authored entries. Only the nine fresh publications enter the separate #87 semantic comparison. Reuse contributes no additional translations.

## Reproducible inputs

- The runner, direct CLI, workers and oracle source were built at [clean main f3216fae](https://github.com/sh4869221b/yakuori/tree/f3216fae664d0fb532ea7e4c37d977b21386f706), following #159. The research build for PFML context was not used.
- [Official GGUF revision](https://huggingface.co/pfnet/plamo-3-translate-0.8b-GGUF/blob/437115d67f543bcf630eac1cdc0735f8cdee4b2e/plamo-3-translate-0.8b-Q4_K_M.gguf) registered as `plamo3-08b`, 573,126,848 bytes, SHA-256 `70891ec70dc7ab4205745a38307867c2881b99239f20327927633abfe4bc9ec6`. PLaMo 3 Translate 0.8B, Q4_K_M on disk, `q4k` at runtime.
- [fixture-candidates-v2](fixtures.json) SHA-256 `c7633fc20859bd060ef546a9967596124d6da794d1ec9b859c80a9c59e056efa`. [criteria-amd-v1](criteria-amd.json) SHA-256 `a66acd84f43160cb09192add140584948361f9aa90fb6a90148be23829de6d91`. No limits or criteria changed.
- Linux 7.3.9-2-cachyos amd64, Ryzen 7 9700X (16 logical CPUs), 33,016,188,928 bytes RAM. AMD Radeon RX 9070 XT, RADV GFX1201, Mesa 26.3.2-arch3.2, PCI `0000:03:00.0`, 17,095,983,104 bytes dedicated VRAM. The driver emitted its non-conformant RADV warning.
- Go 1.27.5, `CGO_ENABLED=0`, `-tags gpu`. The CLI and workers reported requested and effective `webgpu`, `yakuori/native-v1`, `yakuori/vulkan-v1`, `vulkan-resident`, f32 KV, 4,096 resident context tokens. Greedy policy, seed 0, stops 1 and 16, 2,048 output tokens, 30 s request timeout. The independent reader was a separate offline build of `w3strings 0.2.0` from the locked oracle project.
- One repetition per condition, one active worker at a time. Desktop active, OS page cache retained. Before baseline, terms and protected respectively, the GPU reported 7%, 5% and 5% busy with 1,727,504,384, 1,738,457,088 and 1,744,711,680 device bytes in use. These device-wide figures are separate from worker residency.

## Measured worker pairs

Each row is a fresh worker with an empty fixture TM followed by a second worker that reloads the model and reuses that TM. Seconds are wall times. Load and generation are fresh subintervals. GPU activity is the number of fresh generation calls with advancing AMD DRM counters over all completed calls. RSS is the direct child's high-water value. VRAM is the per-worker sampled maximum at a nominal 100 ms interval and may miss shorter peaks.

| Condition | Fixture | GPU activity | Fresh s | Load s | Generate s | RSS bytes | VRAM bytes | Reuse s |
| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| baseline | better-keybinds-en | 19 / 19 | 1.166015 | 0.6847 | 0.4246 | 643665920 | 619257856 | 0.720869 |
| baseline | monster-of-the-week-en | 30 / 30 | 1.255774 | 0.6836 | 0.5176 | 643825664 | 619454464 | 0.730538 |
| baseline | representative-authored-en | 6 / 6 | 1.201596 | 0.6828 | 0.4647 | 643719168 | 619454464 | 0.714207 |
| terms | better-keybinds-en | 19 / 19 | 1.167449 | 0.6843 | 0.4207 | 641691648 | 619257856 | 0.724379 |
| terms | monster-of-the-week-en | 30 / 30 | 1.260270 | 0.6876 | 0.5171 | 644046848 | 619454464 | 0.739054 |
| terms | representative-authored-en | 6 / 6 | 1.225343 | 0.6909 | 0.4817 | 645890048 | 619454464 | 0.735790 |
| protected | better-keybinds-en | 19 / 19 | 1.159241 | 0.6865 | 0.4230 | 641417216 | 619257856 | 0.718101 |
| protected | monster-of-the-week-en | 30 / 30 | 1.264018 | 0.6903 | 0.5183 | 645636096 | 619454464 | 0.731851 |
| protected | representative-authored-en | 6 / 6 | 1.230174 | 0.6856 | 0.4953 | 644206592 | 619454464 | 0.728418 |

Every fresh worker met the approved limits of 60 s, 25,769,803,776 RSS bytes and 12,884,901,888 sampled VRAM bytes. Each group generated 19, 30 and 6 translations respectively, with one authored empty unit unchanged. The 56 entries per group all passed final validation and TM verification. Reuse validated 19, 30 and 7 TM entries, issued zero generation calls and published the same bytes. The independent reader compared all 18 published files. All three measurement records were complete. The paired runs excluding the oracle build took 5.797, 5.858 and 5.837 s respectively. Oracle builds took 1.382, 1.230 and 1.237 s. These single trials do not estimate a speedup.

## Binding the private results

The [three glossary conditions](README.md#pinned-terminology-comparisons) follow the table order. Run IDs `fixture-000-fresh` through `fixture-002-fresh` refer to the same ordered inputs in each private `run.json`. Use the record digest together with each unique publication run ID when joining reviews. Run files, publication IDs, original text, translations and TM databases stay local.

| Condition | Private run.json SHA-256 | Translation profile SHA-256 | Authored output SHA-256 |
| --- | --- | --- | --- |
| baseline | `87da89d1e3c816b224eb9872975ee940d73f370ae774da25d9580f95da5ccde4` | `f0e7774c860ab253e83eec5cd7d32662af738f58ecdc74a2aafb26b793e323db` | `2b63c90996684d5e47a8de5ed68d444e2f848361502b8ab8af7044bca966a494` |
| terms | `6d37160e03fbff7893d2e3c2f2aefdf69e1a5d47524c43612f6888abcb553a85` | `06f55af7a148df3a0fc7fb4a9dfa678f25850e958f942d378e236cf3f14ac1d8` | `7c63ee8d36c833e4e84312e356c74956b49c9384fde0ee0d56398905b8be7440` |
| protected | `7fd3f0cf51e0cd26b89603ce9b7441521363145e5a79c4815213308c4d04dfe0` | `65f23d2b4f72b3c9f762dc476de93731ee52c1281428d033797725b2c68567ef` | `980aa2cfe8db7bf60cb67d50fb583c7eb7756aa8d970017860a122c479c6f34a` |

The two MOD output digests were identical across the three comparisons. BetterKeybinds used `6bd779254aea55914480f9d8b0e5f33aa60b74b05922a1147d0ebdd80970c116` and MonsterOfTheWeek used `3cb4243856eb722868d6950d2358ed6b1cb731b9d6305f50373915aad566d7c1`. This identifies files for review without inferring translation quality.

## Run it locally

Use the clean commit above, a selected copy of the pinned model and a new private directory on Btrfs or ext4. Set `EVIDENCE` to that directory. The CLI and the runner use separate TM locations. Retain the fixture notices and keep all private material outside the checkout.

```sh
set -eu
umask 077
export CGO_ENABLED=0 GOTOOLCHAIN=local GOPROXY=off
export VK_DRIVER_FILES=/usr/share/vulkan/icd.d/radeon_icd.json
: "${EVIDENCE:?set a private output root}"
go build -tags gpu -o "$EVIDENCE/runner" ./tools/acceptance/cmd/run
go build -tags gpu -o "$EVIDENCE/gpu" ./cmd/yakuori
go build -o "$EVIDENCE/cpu" ./cmd/yakuori
"$EVIDENCE/gpu" doctor --check-model --backend webgpu
"$EVIDENCE/cpu" doctor --check-model --backend cpu
dev=/sys/bus/pci/devices/0000:03:00.0
for mode in baseline terms protected; do
  set --
  case "$mode" in
    terms) sha=92d0b35a2ff2a2381b992696a0e5f6b06bb27fdbcdddcf5f847304b933589635 ;;
    protected) sha=88d015bd65042e2b3729896c123233aa453bab3f12bad97667a1d0e22d74ddd2 ;;
  esac
  if [ "$mode" != baseline ]; then
    set -- --glossary "$PWD/tools/acceptance/testdata/representative-$mode-v1.json" --glossary-sha256 "$sha"
  fi
  "$EVIDENCE/runner" --measure --backend webgpu --gpu-pci 0000:03:00.0 \
    --manifest docs/evidence/acceptance/fixtures.json --criteria docs/evidence/acceptance/criteria-amd.json \
    --root "$PWD" --repository "$PWD" --evidence "$EVIDENCE/$mode" \
    --model-id plamo3-08b --model-sha256 70891ec70dc7ab4205745a38307867c2881b99239f20327927633abfe4bc9ec6 \
    --model-quant Q4_K_M --model-quant-source 'pfnet/plamo-3-translate-0.8b-GGUF@437115d67f543bcf630eac1cdc0735f8cdee4b2e plamo-3-translate-0.8b-Q4_K_M.gguf' \
    --conditions "Desktop active, GPU busy $(cat "$dev/gpu_busy_percent") percent and device VRAM $(cat "$dev/mem_info_vram_used") bytes before run, OS page cache retained" \
    --repeat-index 1 --repeat-total 1 --game witcher3 --artifact acceptance "$@"
done
```

For the direct CLI regression, repeat the following for each selected source and condition using a new output path. Set `CLI` to the CPU or GPU binary and `BACKEND` to `cpu` or `webgpu` respectively. Pass only `--glossary FILE` as extra arguments for the corresponding two glossary cases. For baseline use `set --`.

```sh
"$CLI" localize --format w3strings --game witcher3 --artifact acceptance \
  --source-language en --target-language ja --backend "$BACKEND" \
  "$@" --output "$NEW" "$SOURCE"
```

All nine WebGPU CLI publications matched the measured outputs. All nine explicit CPU publications passed and the CPU-only binary refused a WebGPU model check. The independent reader agreed on IDs and key relations. It sorts strings by encoded ID, so the raw tables were also checked for original decoded ID order. Each CPU group matched 55 of 56 WebGPU translations byte for byte. MonsterOfTheWeek ID `2119001023` differed in every group (946 vs 944 bytes for the entire artifact). No backend substitution or retry was used. This comparison establishes function on both backends without assuming identical wording. CUDA, ROCm, game installation and in-game behavior were outside this run.
