FROM golang:1.27.5-trixie AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /binary ./cmd/ravens

FROM gcr.io/distroless/static-debian13:nonroot
COPY --from=build /binary /ravens
ENV RAVENS_DATA=/data
VOLUME /data
EXPOSE 7841 7842
ENTRYPOINT ["/ravens"]
CMD ["serve", "-public", "0.0.0.0:7841", "-owner", "0.0.0.0:7842"]
