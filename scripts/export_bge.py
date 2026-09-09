import os
import shutil
import torch

from transformers import AutoModel, AutoTokenizer

MODEL_NAME = "F:/Program/onnx-models/bge-src"
OUT_DIR = "F:/Program/onnx-models/bge-onnx"
MAX_LEN = 128  # 仅用于导出时的占位形状；实际 seq 靠 dynamic_axes 动态化

os.makedirs(OUT_DIR, exist_ok=True)

print("loading tokenizer + model:", MODEL_NAME)
tokenizer = AutoTokenizer.from_pretrained(MODEL_NAME)
model = AutoModel.from_pretrained(MODEL_NAME)
model.eval()


class Wrapper(torch.nn.Module):
    def __init__(self, m):
        super().__init__()
        self.m = m

    def forward(self, input_ids, attention_mask, token_type_ids):
        out = self.m(
            input_ids=input_ids,
            attention_mask=attention_mask,
            token_type_ids=token_type_ids,
        )
        return out.last_hidden_state  # [batch, seq, 384]


wrap = Wrapper(model)
wrap.eval()

input_ids = torch.randint(0, 1000, (1, MAX_LEN), dtype=torch.long)
attention_mask = torch.ones(1, MAX_LEN, dtype=torch.long)
token_type_ids = torch.zeros(1, MAX_LEN, dtype=torch.long)

onnx_path = os.path.join(OUT_DIR, "model.onnx")
print("exporting ->", onnx_path)
torch.onnx.export(
    wrap,
    (input_ids, attention_mask, token_type_ids),
    onnx_path,
    input_names=["input_ids", "attention_mask", "token_type_ids"],
    output_names=["last_hidden_state"],
    dynamic_axes={
        "input_ids": {0: "batch", 1: "seq"},
        "attention_mask": {0: "batch", 1: "seq"},
        "token_type_ids": {0: "batch", 1: "seq"},
        "last_hidden_state": {0: "batch", 1: "seq"},
    },
    opset_version=14,
    do_constant_folding=True,
)
print("exported:", onnx_path, os.path.getsize(onnx_path), "bytes")

vocab = getattr(tokenizer, "vocab_file", None)
if vocab and os.path.exists(vocab):
    shutil.copy(vocab, os.path.join(OUT_DIR, "vocab.txt"))
    print("copied vocab:", vocab)
else:
    print("WARN vocab not found at", vocab)

# 将外部数据（.onnx.data）内联为单一自包含文件，避免部署时遗漏 .data 导致
# "External data path does not exist" 报错。最终产物为 OUT_DIR/bge-small-zh.onnx。
import onnx as _onnx

_raw = os.path.join(OUT_DIR, "model.onnx")
_single = os.path.join(OUT_DIR, "bge-small-zh.onnx")
print("inlining external data ->", _single)
_m = _onnx.load(_raw)  # 自动加载同目录 model.onnx.data
_onnx.save(_m, _single, save_as_external_data=False)
# 清理中间产物
if os.path.exists(_raw):
    os.remove(_raw)
_data = os.path.join(OUT_DIR, "model.onnx.data")
if os.path.exists(_data):
    os.remove(_data)
print("final single-file model:", _single, os.path.getsize(_single), "bytes")
