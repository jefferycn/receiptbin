# ReceiptBin：多阶段构建，静态 Go 二进制 + alpine。
# 构建阶段
FROM golang:1.27.4-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
# BuildKit 缓存挂载（模块缓存 + 编译缓存，留在构建器里不进镜像）：
# 改代码后重建只编改动部分，不再每次全量编译 modernc.org/sqlite。
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /receiptbin .

# 运行阶段：alpine（约 7MB）+ poppler-utils（pdftotext 提 PDF 文本）。
# 不用 scratch：群晖老版本 Docker 在 FROM scratch 之后会报 unexpected EOF
# 导致构建失败；alpine 还自带 shell，方便排障。
# 二进制是纯静态的（CGO_ENABLED=0），不需要任何运行时依赖；
# 外部依赖只有一个 CLI：pdftotext（官网导出 PDF 提文本）。
# 照片 OCR 已移除（v2.16）：照片发给助手识别，机器接口入库。
FROM alpine:3.21
ENV DATA_DIR=/data
RUN apk add --no-cache poppler-utils
COPY --from=build /receiptbin /receiptbin
VOLUME /data
EXPOSE 8080
ENTRYPOINT ["/receiptbin"]
