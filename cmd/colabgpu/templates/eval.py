# /// script
# requires-python = ">=3.10"
# dependencies = ["torch", "transformers", "peft"]
# ///
import json, os, torch
from peft import PeftModel
from transformers import AutoModelForCausalLM, AutoTokenizer

MODEL = os.environ.get("MODEL", "Qwen/Qwen2.5-0.5B-Instruct")
RANK, WORLD = int(os.environ.get("COLABGPU_RANK", "0")), max(1, int(os.environ.get("COLABGPU_WORLD_SIZE", "1")))
ADAPTER = "./out"
OUT_FILE = "./out/eval_results.jsonl"

def load_prompts(path="eval.jsonl"):
    if os.path.isfile(path):
        with open(path, encoding="utf-8") as f:
            return [json.loads(line)["prompt"] for line in f if line.strip()]
    return ["What is 6 * 7? Answer concisely.", "Write a one-line Python lambda to reverse a string."]

tok = AutoTokenizer.from_pretrained(MODEL)
model = AutoModelForCausalLM.from_pretrained(MODEL, torch_dtype="auto", device_map="auto")
if os.path.isfile(os.path.join(ADAPTER, "adapter_config.json")):
    model = PeftModel.from_pretrained(model, ADAPTER)

os.makedirs("./out", exist_ok=True)
with open(OUT_FILE, "w", encoding="utf-8") as out_f:
    for i, prompt in enumerate(load_prompts()):
        if i % WORLD != RANK:
            continue
        inputs = tok(prompt, return_tensors="pt").to(model.device)
        with torch.no_grad():
            ids = model.generate(**inputs, max_new_tokens=96)
        reply = tok.decode(ids[0][inputs["input_ids"].shape[1]:], skip_special_tokens=True).strip()
        row = {"idx": i, "prompt": prompt, "response": reply}
        line = json.dumps(row)
        print(line, flush=True)
        out_f.write(line + "\n")
