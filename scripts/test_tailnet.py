import copy
import json
import os
import subprocess
import sys
import unittest
from unittest.mock import patch

import tailnet

IP = "100.90.80.70"
ORIGIN = "https://tv.example.ts.net"


class TailnetTest(unittest.TestCase):
    def test_invalid(self):
        with patch("tailnet.subprocess.run") as run:
            for value in ("", "0.0.0.0", "::", "::1", "127.0.0.1", "192.168.1.2",
                          "10.1.1.1", "100.63.255.255", "100.128.0.1", "100.100.0.5",
                          "100.115.93.1", "100.100.100.100", "100.101.102.103",
                          IP + "/32", IP + ",127.0.0.1", IP + ":8080", IP + "\n"):
                with self.subTest(ip=value), self.assertRaises(ValueError):
                    tailnet.render(value, ORIGIN)
            for value in ("", "http://tv.example.ts.net", "https://evil.test",
                          ORIGIN + "/", ORIGIN + ":443", ORIGIN + ".evil", ORIGIN + "\n"):
                with self.subTest(origin=value), self.assertRaises(ValueError):
                    tailnet.render(IP, value)
            with self.assertRaises(ValueError):
                tailnet.render(IP, ORIGIN, "http://user:password@example.test")
            run.assert_not_called()

    def test_compose_roundtrip(self):
        with patch.dict(os.environ, MIRAKURUN_URL="http://unwanted.test",
                        COMPOSE_FILE="compose.ipv6.yaml"):
            model = tailnet.render(IP, ORIGIN)
        result = subprocess.run(
            ["docker", "compose", "--env-file", os.devnull, "-f", "-",
             "config", "--format", "json"], input=json.dumps(model),
            cwd=tailnet.ROOT, text=True, stdout=subprocess.PIPE, check=True)
        tailnet.check(json.loads(result.stdout), IP, ORIGIN, "")
        for mutation in ("extra", "wildcard", "ice", "app"):
            changed = copy.deepcopy(model)
            media = changed["services"]["media"]
            if mutation == "extra":
                media["ports"].append(dict(media["ports"][0], target=9997))
            if mutation == "wildcard":
                media["ports"][1]["host_ip"] = "0.0.0.0"
            if mutation == "ice":
                media["environment"]["MTX_WEBRTCADDITIONALHOSTS"] = "127.0.0.1"
            if mutation == "app":
                changed["services"]["app"]["ports"] = media["ports"]
            with self.subTest(mutation=mutation), self.assertRaises(ValueError):
                tailnet.check(changed, IP, ORIGIN, "")

    def test_invalid_lan(self):
        with patch("tailnet.subprocess.run") as run:
            for lan in ("", "0.0.0.0", "127.0.0.1", "::", "::1", "::ffff:192.168.1.20",
                        "169.254.1.1", "172.32.0.1", "192.0.2.1", IP, "192.168.1.20:18080",
                        "192.168.1.20/24", "192.168.1.20,10.0.0.1", "192.168.1.20\n"):
                with self.subTest(lan=lan), self.assertRaises(ValueError):
                    tailnet.render(IP, ORIGIN, lan=lan)
            for ip, origin in ((IP, None), (None, ORIGIN), ("", ""), ("", ORIGIN)):
                with self.assertRaises(ValueError):
                    tailnet.render(ip, origin, lan="192.168.1.20")
            with self.assertRaises(ValueError):
                tailnet.render()
            run.assert_not_called()

    def test_lan_and_combined(self):
        for ip, origin in ((None, None), (IP, ORIGIN), (IP, tailnet.direct_origin(IP))):
            lan = "192.168.1.20"
            model = tailnet.render(ip, origin, lan=lan)
            result = subprocess.run(
                ["docker", "compose", "--env-file", os.devnull, "-f", "-",
                 "config", "--format", "json"], input=json.dumps(model),
                cwd=tailnet.ROOT, text=True, stdout=subprocess.PIPE, check=True)
            expanded = json.loads(result.stdout)
            tailnet.check(expanded, ip, origin, "", lan)
            media = expanded["services"]["media"]
            expected = {(lan, "tcp", 8081), (lan, "udp", 8189)}
            if ip:
                host = "127.0.0.1" if origin == ORIGIN else IP
                expected.update({(host, "tcp", 8080), (ip, "udp", 8189)})
            self.assertEqual({(p["host_ip"], p["protocol"], p["target"])
                              for p in media["ports"]}, expected)
            env = expanded["services"]["app"]["environment"]
            self.assertEqual(env["LIVUE_LAN_IP"], lan)
            self.assertEqual(env.get("LIVUE_ORIGIN"), origin)
            self.assertEqual(env.get("LIVUE_TAILNET_IP"), ip)
            self.assertEqual(media["environment"]["MTX_WEBRTCADDITIONALHOSTS"],
                             f"{ip},{lan}" if ip else lan)
            next(p for p in media["ports"] if p["target"] == 8081)["target"] = 8080
            with self.assertRaises(ValueError):
                tailnet.check(expanded, ip, origin, "", lan)

    def test_standard_compose(self):
        cmd = ["docker", "compose", "--env-file", os.devnull, "-f", "compose.yaml",
               "config", "--format", "json"]
        for bind in (None, "127.0.0.1", "192.168.1.20", IP):
            env = dict(os.environ, LIVUE_HTTP_PORT="19180", LIVUE_WEBRTC_PORT="9189")
            env.pop("LIVUE_BIND_IP", None)
            if bind:
                env["LIVUE_BIND_IP"] = bind
            services = json.loads(subprocess.check_output(cmd, cwd=tailnet.ROOT, env=env))["services"]
            address = bind or "0.0.0.0"
            self.assertEqual(services["app"]["environment"]["LIVUE_BIND_IP"], address)
            self.assertEqual({(p["host_ip"], p["protocol"], int(p["published"]), p["target"])
                              for p in services["media"]["ports"]},
                             {(address, "tcp", 19180, 8080), (address, "udp", 9189, 9189)})

    def test_lan_compose(self):
        cmd = ["docker", "compose", "--env-file", os.devnull, "-f", "compose.yaml",
               "-f", "compose.lan.yaml", "config", "--format", "json"]
        env = dict(os.environ, LIVUE_LAN_IP="", LIVUE_HTTP_PORT="19180", LIVUE_WEBRTC_PORT="9189")
        missing = subprocess.run(cmd, cwd=tailnet.ROOT, capture_output=True, env=env)
        self.assertNotEqual(missing.returncode, 0)
        lan = env["LIVUE_LAN_IP"] = "192.168.1.20"
        model = json.loads(subprocess.check_output(cmd, cwd=tailnet.ROOT, env=env))
        media = model["services"]["media"]
        self.assertEqual({(p["host_ip"], p["protocol"], int(p["published"]), p["target"])
                          for p in media["ports"]}, {(lan, "tcp", 19180, 8081), (lan, "udp", 9189, 9189)})
        self.assertEqual(media["environment"]["MTX_WEBRTCLOCALUDPADDRESS"], ":9189")
        self.assertEqual(media["environment"]["MTX_WEBRTCADDITIONALHOSTS"], lan)
        self.assertNotIn("LIVUE_BIND_IP", model["services"]["app"]["environment"])
        self.assertEqual(model["services"]["app"]["environment"]["LIVUE_LAN_IP"], lan)

    def test_direct_http(self):
        model = tailnet.render(IP, tailnet.direct_origin(IP))
        ports = model["services"]["media"]["ports"]
        self.assertEqual({(p["host_ip"], p["protocol"], int(p["published"]), p["target"])
                          for p in ports}, {(IP, "tcp", 18080, 8080), (IP, "udp", 8189, 8189)})
        next(p for p in ports if p["protocol"] == "tcp")["host_ip"] = "127.0.0.1"
        with self.assertRaises(ValueError):
            tailnet.check(model, IP, tailnet.direct_origin(IP), "")
        for origin in ("http://100.90.80.71:18080", f"http://{IP}", f"http://{IP}:18080/"):
            with self.assertRaises(ValueError):
                tailnet.validate(IP, origin, "")

    def test_cli_modes(self):
        cli = [sys.executable, "-B", str(tailnet.ROOT / "scripts/tailnet.py")]
        for options in (["--ip", IP], ["--http-ip", IP, "--origin", ORIGIN],
                        ["--ip", IP, "--origin", tailnet.direct_origin(IP)],
                        ["--http-ip", IP, "--ip", IP]):
            result = subprocess.run(cli + options, capture_output=True)
            self.assertEqual(result.returncode, 2)
            self.assertFalse(result.stdout)
        lan = "192.168.1.20"
        source = "http://192.168.1.20:40772"
        output = subprocess.check_output(cli + ["--http-ip", IP, "--lan-ip", lan,
                                                "--mirakurun-url", source])
        tailnet.check(json.loads(output), IP, tailnet.direct_origin(IP), source, lan)

    def test_codec(self):
        with patch.dict(os.environ, LIVUE_VIDEO_CODEC="bad", LIVUE_HTTP_PORT="19999", LIVUE_WEBRTC_PORT="19998"):
            model = tailnet.render(IP, ORIGIN, codec="av1")
        self.assertEqual(model["services"]["app"]["environment"]["LIVUE_VIDEO_CODEC"], "av1")
        with self.assertRaises(ValueError):
            tailnet.check(model, IP, ORIGIN, "")

    def test_explicit_source(self):
        url = "http://receiver.example:40772"
        model = tailnet.render(IP, ORIGIN, url)
        self.assertEqual(model["services"]["app"]["environment"]["MIRAKURUN_URL"], url)


if __name__ == "__main__":
    unittest.main()
