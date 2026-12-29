"""Render a validated Compose model without contacting the daemon or starting services."""
import argparse
import ipaddress
import json
import os
from pathlib import Path
import re
import subprocess

ROOT = Path(__file__).resolve().parents[1]
LABEL = r"[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?"
RESERVED = tuple(map(ipaddress.IPv4Network, (
    "100.100.0.0/24", "100.100.100.0/24", "100.115.92.0/23", "100.101.102.103/32",
)))


def direct_origin(ip):
    return f"http://{ip}:18080"


def validate_tailnet(ip, origin):
    address = ipaddress.IPv4Address(ip)
    if (str(address) != ip or address not in ipaddress.IPv4Network("100.64.0.0/10")
            or any(address in block for block in RESERVED)):
        raise ValueError("expected a non-reserved Tailscale device IPv4 address")
    if origin != direct_origin(ip) and not re.fullmatch(rf"https://{LABEL}\.{LABEL}\.ts\.net", origin):
        raise ValueError("expected the exact HTTP IP origin or https://machine.tailnet.ts.net")

LAN_RANGES = tuple(map(ipaddress.IPv4Network, ("10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16")))


def validate(ip, origin, source, lan=None):
    if ip is None and origin is None:
        if lan is None:
            raise ValueError("supply --lan-ip or both --ip and --origin")
    elif ip is None or origin is None:
        raise ValueError("--ip and --origin must be supplied together")
    else:
        validate_tailnet(ip, origin)
    if lan is not None:
        address = ipaddress.IPv4Address(lan)
        if str(address) != lan or not any(address in network for network in LAN_RANGES):
            raise ValueError("expected an explicit RFC 1918 LAN IPv4 address")
    if source:
        match = re.fullmatch(rf"https?://{LABEL}(?:\.{LABEL})*(?::([0-9]{{1,5}}))?", source)
        if not match or not 1 <= int(match[1] or 80) <= 65535:
            raise ValueError("expected an HTTP(S) Mirakurun / mirakc URL without credentials, path or query")


def app_environment(ip, origin, lan):
    app = {}
    if ip:
        app["LIVUE_ORIGIN"] = origin
        app["LIVUE_TAILNET_IP"] = ip
    if lan:
        app["LIVUE_LAN_IP"] = lan
    return app


def check(model, ip, origin, source, lan=None, codec="h264"):
    validate(ip, origin, source, lan)
    services = model["services"]
    app, media = services["app"], services["media"]
    ports = [(p.get("host_ip"), p["protocol"], int(p["published"]), p["target"])
             for p in media["ports"]]
    expected = []
    if ip:
        host = ip if origin == direct_origin(ip) else "127.0.0.1"
        expected.extend([(host, "tcp", 18080, 8080), (ip, "udp", 8189, 8189)])
    if lan:
        expected.extend([(lan, "tcp", 18080, 8081), (lan, "udp", 8189, 8189)])
    hosts = ",".join(filter(None, [ip, lan]))
    if (set(services) != {"app", "media"} or app.get("ports")
            or app.get("network_mode") != "service:media" or media.get("network_mode")
            or sorted(ports, key=str) != sorted(expected, key=str)
            or media["environment"] != {"MTX_WEBRTCADDITIONALHOSTS": hosts,
                                       "MTX_WEBRTCIPSFROMINTERFACES": "no",
                                       "MTX_WEBRTCLOCALUDPADDRESS": ":8189"}
            or app["environment"] != {**app_environment(ip, origin, lan), "MIRAKURUN_URL": source,
                                      "LIVUE_VIDEO_CODEC": codec, "LIVUE_HTTP_PORT": "18080",
                                      "LIVUE_WEBRTC_PORT": "8189"}):
        raise ValueError("unexpected Compose ports, network or environment")


def render(ip=None, origin=None, source="", lan=None, codec="h264"):
    validate(ip, origin, source, lan)
    if codec not in ("h264", "h265", "av1"):
        raise ValueError("unsupported video codec")
    ports = []
    if ip:
        host = ip if origin == direct_origin(ip) else "127.0.0.1"
        ports += [f"{host}:18080:8080", f"{ip}:8189:8189/udp"]
    if lan:
        ports += [f"{lan}:18080:8081", f"{lan}:8189:8189/udp"]
    hosts = ",".join(filter(None, [ip, lan]))
    settings = "\n      ".join(f"{k}: {json.dumps(v)}" for k, v in app_environment(ip, origin, lan).items())
    override = f"""
services:
  media:
    ports: !override {json.dumps(ports)}
    environment:
      MTX_WEBRTCADDITIONALHOSTS: "{hosts}"
      MTX_WEBRTCIPSFROMINTERFACES: "no"
  app:
    environment:
      LIVUE_BIND_IP: !reset null
      {settings}
"""
    env = {k: v for k, v in os.environ.items() if not k.startswith("COMPOSE_")}
    env.update(LIVUE_BIND_IP="127.0.0.1", MIRAKURUN_URL=source, LIVUE_VIDEO_CODEC=codec, LIVUE_HTTP_PORT="18080", LIVUE_WEBRTC_PORT="8189")
    result = subprocess.run(
        ["docker", "compose", "--env-file", os.devnull, "-p", "livue-tailnet",
         "-f", "compose.yaml", "-f", "-", "config", "--format", "json"],
        cwd=ROOT, env=env, input=override, text=True, stdout=subprocess.PIPE, check=True)
    model = json.loads(result.stdout)
    check(model, ip, origin, source, lan, codec)
    return model


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument("--ip", help="Tailscale IPv4 for HTTPS Serve, requires --origin")
    mode.add_argument("--http-ip", help="Tailscale IPv4 for direct HTTP on port 18080")
    parser.add_argument("--lan-ip")
    parser.add_argument("--origin")
    parser.add_argument("--mirakurun-url", default="")
    parser.add_argument("--codec", choices=["h264", "h265", "av1"], default="h264")
    args = parser.parse_args()
    if args.http_ip is not None:
        if args.origin is not None:
            parser.error("--http-ip cannot be combined with --origin")
        args.ip = args.http_ip
        args.origin = direct_origin(args.ip)
    elif args.origin is not None and not args.origin.startswith("https://"):
        parser.error("--origin is for HTTPS Serve only")
    try:
        print(json.dumps(render(args.ip, args.origin, args.mirakurun_url, args.lan_ip, args.codec), indent=2))
    except (ValueError, KeyError, subprocess.CalledProcessError) as exc:
        parser.error(str(exc))
