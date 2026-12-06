# /// script
# requires-python = ">=3.10"
# dependencies = ["torch", "transformers", "datasets", "peft", "trl", "accelerate"]
# ///
import os, re, signal, sys
from datasets import Dataset
from peft import LoraConfig
from trl import GRPOConfig, GRPOTrainer

MODEL = os.environ.get("MODEL", "Qwen/Qwen2.5-0.5B-Instruct")
OUT = "./out"

def reward_format_math(completions, **kwargs):
    scores = []
    for text in completions:
        val = text if isinstance(text, str) else text[0]["content"]
        s = 0.5 if re.search(r"<think>.*?</think>", val, re.S) else 0.0
        if "42" in val.splitlines()[-1:]:
            s += 1.0
        scores.append(s)
    return scores

prompts = [
    {"prompt": [{"role": "user", "content": "What is 6 * 7? Think inside <think>...</think> then give the answer."}]}
    for _ in range(16)
]
ds = Dataset.from_list(prompts)

cfg = GRPOConfig(
    output_dir=OUT,
    max_steps=int(os.environ.get("MAX_STEPS", "10")),
    per_device_train_batch_size=2,
    num_generations=2,
    learning_rate=5e-5,
    logging_steps=1,
    save_steps=5,
)
trainer = GRPOTrainer(
    model=MODEL,
    reward_funcs=reward_format_math,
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
print(f"Saved GRPO adapter to {OUT}")
