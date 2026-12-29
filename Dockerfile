FROM node:24-alpine AS ui
WORKDIR /ui
COPY ui/package*.json ./
RUN npm ci --no-audit --no-fund
COPY ui/ ./
RUN npm run build && cat LICENSE.shadcn-vue LICENSE.tailwindcss >> dist/licenses.md

FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod .
COPY cmd/livue ./cmd/livue
RUN CGO_ENABLED=0 go build -trimpath -o /livue ./cmd/livue

FROM alpine:3.23
RUN apk add --no-cache ffmpeg
WORKDIR /app
COPY --from=build /livue .
COPY --from=ui /ui/dist ./ui/dist
USER 65534:65534
ENTRYPOINT ["/app/livue"]
