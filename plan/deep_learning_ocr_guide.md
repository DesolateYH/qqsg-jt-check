# 深度学习 OCR 实战指南 (QQ三国版)

本文档专为计算机专业背景开发者设计，旨在指导如何从零开始构建、微调并部署一个针对游戏内字体的深度学习 OCR 系统。

## 1. 架构概述

由于 Go 语言在深度学习推理方面的生态不如 Python 成熟，我们采用 **微服务架构**：
*   **Go 主程序**: 负责截图、图像预处理（切片）、业务逻辑。
*   **Python OCR 服务**: 运行 PaddleOCR 模型，提供 HTTP 接口。
*   **交互**: Go -> HTTP POST 图片 -> Python -> 返回 JSON 结果。

## 2. 环境搭建 (Python)

你需要一个 Python 环境来运行 OCR 服务和进行模型训练。

### 2.1 安装 Conda (推荐)
为了避免污染系统环境，推荐安装 [Miniconda](https://docs.conda.io/en/latest/miniconda.html)。

### 2.2 创建环境
打开终端 (PowerShell 或 CMD)，执行：

```bash
# 创建名为 paddle_env 的环境，Python 版本 3.9
conda create -n paddle_env python=3.9 -y

# 激活环境
conda activate paddle_env
```

### 2.3 安装依赖
进入项目的 `python_service` 目录：

```bash
cd c:\Users\DesolateYH\GolandProjects\qqsg-jt-check\python_service
pip install -r requirements.txt
```

> **注意**: 如果你有 NVIDIA 显卡且想用 GPU 加速，请先安装 GPU 版 PaddlePaddle (参考 [官网](https://www.paddlepaddle.org.cn/install/quick?docurl=/documentation/docs/zh/install/pip/windows-pip.html))，然后再运行 pip install。

## 3. 快速启动 (使用通用模型)

在开始复杂的训练之前，先验证代码是否跑得通。

1.  **启动 Python 服务**:
    ```bash
    python ocr_server.py
    ```
    服务将在 `http://127.0.0.1:8000` 启动。

2.  **测试识别**:
    你可以使用 Postman 或编写简单的代码发送一张包含文字的图片到 `POST http://127.0.0.1:8000/ocr`。

## 4. 进阶：微调模型 (Fine-tuning)

通用模型对游戏字体的识别率可能不够完美。如果你发现识别率低，请按以下步骤微调。

### 4.1 数据准备 (Labeling)

我们需要使用 `PPOCRLabel` 工具来标注你的游戏截图。

1.  **安装工具**: `pip install PPOCRLabel`
2.  **启动工具**: `PPOCRLabel --lang ch`
3.  **标注流程**:
    *   **导入**: 导入你的游戏截图文件夹 (建议先用 Go 代码把名字那一列切出来，只标注名字，效率更高)。
    *   **自动标注**: 点击 "Auto Recognition" 预识别。
    *   **修正**: 手动调整框的位置，并修正错误的文字。
    *   **导出**: 点击 "Export Label" 和 "Export Crop Images"。
4.  **划分数据集**: 导出后，你会有 `train.txt` (训练集) 和 `val.txt` (验证集)。

### 4.2 模型训练

1.  **下载 PaddleOCR 源码**:
    ```bash
    git clone https://github.com/PaddlePaddle/PaddleOCR.git
    cd PaddleOCR
    ```
2.  **下载预训练模型**:
    下载 [ch_PP-OCRv4_rec_train.tar](https://paddleocr.bj.bcebos.com/PP-OCRv4/chinese/ch_PP-OCRv4_rec_train.tar) 并解压。
3.  **配置**:
    修改 `configs/rec/PP-OCRv4/ch_PP-OCRv4_rec.yml`，将 `data_dir` 指向你刚才标注的数据目录。
4.  **运行训练**:
    ```bash
    python tools/train.py -c configs/rec/PP-OCRv4/ch_PP-OCRv4_rec.yml
    ```
5.  **导出模型**:
    训练完成后，将 checkpoints 导出为推理模型：
    ```bash
    python tools/export_model.py -c ... -o Global.pretrained_model=./output/... Global.save_inference_dir=./inference/my_model/
    ```

### 4.3 加载微调后的模型

修改 `python_service/ocr_server.py`：

```python
ocr = PaddleOCR(rec_model_dir='path/to/inference/my_model', ...)
```

## 5. Go 客户端集成

在 `internal/ocr/client.go` 中，我们封装了一个 `Recognize` 函数。

```go
// 伪代码示例
func Recognize(imgBytes []byte) (string, error) {
    // POST http://127.0.0.1:8000/ocr
    // Parse JSON
    // Return text
}
```

## 6. 下一步建议

1.  **先跑通流程**: 不用训练，直接运行 `ocr_server.py`，用通用模型识别几张截图试试。
2.  **收集数据**: 如果发现某些字识别错（比如生僻字），把这些图保存下来，积累个 50-100 张，再进行微调。
