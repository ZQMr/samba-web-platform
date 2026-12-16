# 多阶段构建: 前端编译 → Go 编译 → 精简运行镜像
# BASE_IMAGE_PREFIX: 镜像站前缀(.68 直连 docker.io 超时); 可联网环境传空
ARG BASE_IMAGE_PREFIX=docker.1ms.run/library/

FROM ${BASE_IMAGE_PREFIX}node:20-alpine AS frontend
WORKDIR /fe
COPY frontend/package.json frontend/package-lock.json* ./
# NODE_ENV=production 会让 npm 跳过 devDependencies(tsc/vite 装不上), 安装阶段必须显式覆盖。
# 但构建阶段必须切回 production: 否则 vite 继承 NODE_ENV=development 会打出
# dev-mode bundle(jsxDEV 不 tree-shake, 体积翻倍)。安装与构建分开设置。
ENV NODE_ENV=development
RUN npm install --no-audit --no-fund
COPY frontend/ ./
ENV NODE_ENV=production
RUN npm run build

FROM ${BASE_IMAGE_PREFIX}golang:1.24-alpine AS backend
WORKDIR /src
ARG GOPROXY=https://goproxy.cn,direct
ENV GOPROXY=${GOPROXY} GOSUMDB=off GOTOOLCHAIN=local
# go-sqlite3 需要 CGO
RUN apk add --no-cache gcc musl-dev
COPY backend/go.mod backend/go.sum ./
RUN go mod download
COPY backend/ ./
RUN CGO_ENABLED=1 go build -ldflags="-s -w" -o /out/server ./cmd/server && \
    CGO_ENABLED=1 go build -ldflags="-s -w" -o /out/initdb ./cmd/initdb

FROM ${BASE_IMAGE_PREFIX}alpine:3.20
RUN apk add --no-cache cifs-utils ca-certificates tzdata && \
    adduser -D -u 1001 app
WORKDIR /app
COPY --from=backend /out/server /out/initdb /app/
COPY --from=frontend /fe/dist /app/web/dist
COPY backend/config.example.yaml /app/config.example.yaml
COPY deploy/scripts/mount-shares.sh /app/mount-shares.sh
RUN chmod 755 /app/mount-shares.sh
# 配置文件由 volume 挂载(/app/config.yaml), 不打进镜像
# 注意: entrypoint 由 compose 指定(/entrypoint-web.sh, 需要 root 执行 mount),
# 镜像内默认用户仍是 app, compose 里未覆盖 User 时以 root 跑 entrypoint 再降权是二期优化点
EXPOSE 8080
ENTRYPOINT ["/app/server"]
CMD ["-config", "/app/config.yaml"]