# /// script
# requires-python = ">=3.10"
# dependencies = ["torch", "transformers", "datasets", "peft", "trl", "accelerate", "bitsandbytes"]
# ///
import json, os, signal, sys
from datasets import Dataset
from peft import LoraConfig
from trl import SFTConfig, SFTTrainer

MODEL = os.environ.get("MODEL", "Qwen/Qwen2.5-1.5B-Instruct")
OUT = "./out"

def load_rows(path="train.jsonl"):
    if os.path.isfile(path):
        with open(path, encoding="utf-8") as f:
            return [json.loads(line) for line in f if line.strip()]
    return [{"text": f"### Question: Example {i}\n### Answer: Concise response {i}."} for i in range(16)]

ds = Dataset.from_list(load_rows())
cfg = SFTConfig(
    output_dir=OUT,
    max_steps=int(os.environ.get("MAX_STEPS", "20")),
    per_device_train_batch_size=2,
    gradient_accumulation_steps=4,
    learning_rate=2e-4,
    bf16=True,
    logging_steps=1,
    save_steps=10,
)
trainer = SFTTrainer(
    model=MODEL,
    args=cfg,
    train_dataset=ds,
    peft_config=LoraConfig(r=16, lora_alpha=32, target_modules="all-linear"),
)

def on_sigint(signum, frame):
    print("\n[colabgpu] SIGINT received — saving interrupt checkpoint...", file=sys.stderr, flush=True)
    trainer.save_model(os.path.join(OUT, "interrupt-ckpt"))
    sys.exit(130)

signal.signal(signal.SIGINT, on_sigint)
trainer.train()
trainer.save_model(OUT)
print(f"Saved SFT adapter to {OUT}")
