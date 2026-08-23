#!/usr/bin/python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

import base64
import json
import os
import ssl
from datetime import datetime, timezone
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

STATE_PATH = "/var/lib/bmc-redfish/state.json"
ACTION = "/redfish/v1/Systems/1/Actions/ComputerSystem.Reset"
AUTH = "Basic " + base64.b64encode(b"admin:redfish").decode()


def load_state():
    try:
        with open(STATE_PATH, encoding="utf-8") as stream:
            return json.load(stream)
    except (FileNotFoundError, json.JSONDecodeError):
        return {"reset_generation": 0, "last_reset_type": None, "last_reset_at": None}


def save_state(state):
    temporary = STATE_PATH + ".tmp"
    with open(temporary, "w", encoding="utf-8") as stream:
        json.dump(state, stream)
    os.replace(temporary, STATE_PATH)


class Handler(BaseHTTPRequestHandler):
    server_version = "bmc-redfish/1"

    def authorized(self):
        if self.headers.get("Authorization") == AUTH:
            return True
        self.send_response(401)
        self.send_header("WWW-Authenticate", 'Basic realm="bmc-redfish"')
        self.end_headers()
        return False

    def reply(self, status, document=None):
        body = b"" if document is None else json.dumps(document).encode()
        self.send_response(status)
        if body:
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        if body:
            self.wfile.write(body)

    def do_GET(self):
        if not self.authorized():
            return
        if self.path == "/redfish/v1":
            self.reply(200, {
                "@odata.type": "#ServiceRoot.v1_15_0.ServiceRoot",
                "Id": "RootService", "Name": "BMC Redfish Service",
                "Systems": {"@odata.id": "/redfish/v1/Systems"},
            })
        elif self.path == "/redfish/v1/Systems":
            self.reply(200, {
                "@odata.type": "#ComputerSystemCollection.ComputerSystemCollection",
                "Members@odata.count": 1,
                "Members": [{"@odata.id": "/redfish/v1/Systems/1"}],
            })
        elif self.path == "/redfish/v1/Systems/1":
            state = load_state()
            self.reply(200, {
                "@odata.type": "#ComputerSystem.v1_22_0.ComputerSystem",
                "Id": "1", "Name": "Managed bare-metal node",
                "SystemType": "Physical", "PowerState": "On",
                "Status": {"State": "Enabled", "Health": "OK"},
                "Actions": {"#ComputerSystem.Reset": {
                    "target": ACTION,
                    "ResetType@Redfish.AllowableValues": ["ForceRestart", "GracefulRestart", "PowerCycle"],
                }},
                "Oem": {"VM": {
                    "ResetGeneration": state["reset_generation"],
                    "LastResetType": state["last_reset_type"],
                    "LastResetAt": state["last_reset_at"],
                }},
            })
        else:
            self.reply(404, {"error": {"code": "Base.1.0.ResourceMissingAtURI"}})

    def do_POST(self):
        if not self.authorized():
            return
        if self.path != ACTION:
            self.reply(404, {"error": {"code": "Base.1.0.ResourceMissingAtURI"}})
            return
        try:
            length = int(self.headers.get("Content-Length", "0"))
            request = json.loads(self.rfile.read(length) or b"{}")
        except (ValueError, json.JSONDecodeError):
            self.reply(400, {"error": {"code": "Base.1.0.MalformedJSON"}})
            return
        reset_type = request.get("ResetType")
        if reset_type not in ("ForceRestart", "GracefulRestart", "PowerCycle"):
            self.reply(400, {"error": {"code": "Base.1.0.PropertyValueNotInList"}})
            return
        state = load_state()
        state["reset_generation"] += 1
        state["last_reset_type"] = reset_type
        state["last_reset_at"] = datetime.now(timezone.utc).isoformat()
        save_state(state)
        self.reply(204)

    def log_message(self, message, *args):
        print("%s - %s" % (self.address_string(), message % args), flush=True)


os.makedirs(os.path.dirname(STATE_PATH), exist_ok=True)
server = ThreadingHTTPServer(("0.0.0.0", 443), Handler)
context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
context.load_cert_chain("/etc/bmc-redfish/server.crt", "/etc/bmc-redfish/server.key")
server.socket = context.wrap_socket(server.socket, server_side=True)
server.serve_forever()
