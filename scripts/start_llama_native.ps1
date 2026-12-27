param([ValidateRange(1024,65535)][int]$Port = 8080, [ValidateSet('gpu','cpu')][string]$Backend = 'gpu')
$ErrorActionPreference = 'Stop'
$previewRoot = Split-Path -Parent $PSScriptRoot
Set-Location -LiteralPath $previewRoot
$runtime = if ($Backend -eq 'gpu') { 'llama-b10855-vulkan' } else { 'llama-b10855' }
$binary = Join-Path $previewRoot "data/runtime/$runtime/llama-server.exe"
$model = Join-Path $previewRoot 'models/qwen2.5-coder-1.5b-instruct-q4_k_m.gguf'
if (-not (Test-Path -LiteralPath $binary)) { throw "llama.cpp $Backend runtime is not installed. No automatic CPU fallback." }
if (-not (Test-Path -LiteralPath $model)) { throw 'Qwen2.5-Coder-1.5B GGUF model is missing.' }
if (Get-NetTCPConnection -State Listen -LocalPort $Port -ErrorAction SilentlyContinue) { throw "Port $Port is occupied; existing services are not stopped." }
$deviceArgs = if ($Backend -eq 'gpu') { @('--device','Vulkan0','--n-gpu-layers','99') } else { @('--n-gpu-layers','0') }
Write-Host "KIKI OPS local model: http://127.0.0.1:$Port/v1 ($Backend, alias kiki-ops)"
& $binary --model $model --alias kiki-ops --host 127.0.0.1 --port $Port --ctx-size 8192 @deviceArgs --threads 8 --parallel 1 --cors-origins localhost
exit $LASTEXITCODE
