import json
import os
import sys
import traceback

_RPC_IN = os.fdopen(os.dup(0), "rb", buffering=0)
_RPC_OUT = os.fdopen(os.dup(1), "wb", buffering=0)
_DEVNULL = os.open(os.devnull, os.O_RDONLY)
os.dup2(_DEVNULL, 0)
os.close(_DEVNULL)
os.dup2(2, 1)


class _LogBuffer:
    def __init__(self, max_bytes=65536):
        self._max_bytes = max_bytes
        self._chunks = []
        self._size = 0
        self.truncated = False

    def write(self, data):
        if not isinstance(data, str):
            data = str(data)
        encoded = data.encode("utf-8", errors="replace")
        remaining = self._max_bytes - self._size
        if remaining <= 0:
            self.truncated = True
            return len(data)
        if len(encoded) > remaining:
            self._chunks.append(encoded[:remaining].decode("utf-8", errors="ignore"))
            self._size = self._max_bytes
            self.truncated = True
        else:
            self._chunks.append(data)
            self._size += len(encoded)
        return len(data)

    def flush(self):
        return None

    def getvalue(self):
        return "".join(self._chunks)


_LOG_BUF = _LogBuffer()
sys.stdout = _LOG_BUF


class ToolError(Exception):
    def __init__(self, code, message, tool=""):
        super().__init__(f"{code}: {message}")
        self.code = code
        self.message = message
        self.tool = tool


class _RPCClient:
    def __init__(self, reader, writer):
        self._reader = reader
        self._writer = writer
        self._next_id = 0

    def _readline(self):
        buf = bytearray()
        while True:
            ch = self._reader.read(1)
            if not ch:
                break
            buf.extend(ch)
            if ch == b"\n":
                break
        return bytes(buf)

    def request(self, method, params=None):
        self._next_id += 1
        req_id = self._next_id
        frame = {"jsonrpc": "2.0", "id": req_id, "method": method}
        if params is not None:
            frame["params"] = params
        raw = (json.dumps(frame, separators=(",", ":"), ensure_ascii=False) + "\n").encode("utf-8")
        self._writer.write(raw)
        self._writer.flush()
        line = self._readline()
        if not line:
            raise RuntimeError("bridge closed")
        resp = json.loads(line.decode("utf-8"))
        if resp.get("id") != req_id:
            raise RuntimeError("mismatched rpc response id")
        if "error" in resp and resp["error"] is not None:
            err = resp["error"]
            data = err.get("data") or {}
            raise ToolError(
                data.get("code", "code_mode_protocol_error"),
                err.get("message", "rpc error"),
                data.get("tool", ""),
            )
        return resp.get("result")

    def notify_finish(self, result, logs, logs_truncated, error):
        self._next_id += 1
        frame = {
            "jsonrpc": "2.0",
            "id": self._next_id,
            "method": "run.finish",
            "params": {
                "result": result,
                "logs": logs,
                "logs_truncated": logs_truncated,
                "error": error,
            },
        }
        raw = (json.dumps(frame, separators=(",", ":"), ensure_ascii=False) + "\n").encode("utf-8")
        self._writer.write(raw)
        self._writer.flush()


class _AuraSDK:
    ToolError = ToolError

    def __init__(self, rpc):
        self._rpc = rpc
        self._has_output = False
        self._output_value = None

    def list_tools(self):
        return self._rpc.request("tool.list", {})

    def search_tools(self, query="", namespace=None, limit=10):
        if not isinstance(query, str):
            raise TypeError("query must be a string")
        if namespace is not None and not isinstance(namespace, str):
            raise TypeError("namespace must be a string")
        if isinstance(limit, bool) or not isinstance(limit, int) or limit < 1 or limit > 20:
            raise ValueError("limit must be an integer between 1 and 20")
        params = {"query": query, "limit": limit}
        if namespace is not None:
            params["namespace"] = namespace
        return self._rpc.request("tool.search", params)

    def budget(self):
        return self._rpc.request("run.budget", {})

    def call(self, tool, arguments=None, timeout_seconds=None):
        if arguments is None:
            arguments = {}
        if not isinstance(tool, str) or not tool:
            raise ValueError("tool must be a non-empty string")
        if not isinstance(arguments, dict):
            raise TypeError("arguments must be a dict")
        params = {"tool": tool, "arguments": arguments}
        if timeout_seconds is not None:
            if isinstance(timeout_seconds, bool) or not isinstance(timeout_seconds, (int, float)):
                raise TypeError("timeout_seconds must be a positive number")
            if timeout_seconds <= 0:
                raise ValueError("timeout_seconds must be positive")
            params["timeout_seconds"] = timeout_seconds
        res = self._rpc.request("tool.call", params)
        if not res.get("ok"):
            raise ToolError(
                res.get("error_code", "code_mode_tool_error"),
                res.get("error", "tool call failed"),
                tool,
            )
        return res.get("output")

    def batch(self, calls):
        if not isinstance(calls, list):
            raise TypeError("calls must be a list")
        payload = []
        for item in calls:
            if not isinstance(item, dict):
                raise TypeError("each batch call must be a dict")
            tool = item.get("tool")
            args = item.get("arguments")
            if args is None:
                args = {}
            if not isinstance(tool, str) or not tool:
                raise ValueError("batch item tool must be a non-empty string")
            if not isinstance(args, dict):
                raise TypeError("batch item arguments must be a dict")
            entry = {"tool": tool, "arguments": args}
            timeout_seconds = item.get("timeout_seconds")
            if timeout_seconds is not None:
                if isinstance(timeout_seconds, bool) or not isinstance(timeout_seconds, (int, float)):
                    raise TypeError("batch item timeout_seconds must be a positive number")
                if timeout_seconds <= 0:
                    raise ValueError("batch item timeout_seconds must be positive")
                entry["timeout_seconds"] = timeout_seconds
            payload.append(entry)
        res = self._rpc.request("tool.batch", {"calls": payload})
        return res.get("results", [])

    def output(self, value):
        json.dumps(value)
        self._output_value = value
        self._has_output = True


def _format_user_traceback(exc):
    tb = traceback.extract_tb(exc.__traceback__)
    lines = []
    for frame in tb:
        if os.path.basename(frame.filename) == "user_script.py":
            lines.append(f"user_script.py:{frame.lineno} in {frame.name}")
    header = f"{type(exc).__name__}: {exc}"
    if lines:
        return header + " (" + " -> ".join(lines) + ")"
    return header


def _main():
    script_path = os.path.join(os.path.dirname(os.path.abspath(__file__)), "user_script.py")
    rpc = _RPCClient(_RPC_IN, _RPC_OUT)
    sdk = _AuraSDK(rpc)
    env = {"__name__": "__main__", "aura": sdk}
    error_text = ""
    result_value = None
    try:
        with open(script_path, "r", encoding="utf-8") as fh:
            source = fh.read()
        code = compile(source, "user_script.py", "exec")
        exec(code, env, env)
        if sdk._has_output:
            result_value = sdk._output_value
        elif "result" in env:
            json.dumps(env["result"])
            result_value = env["result"]
    except BaseException as exc:
        if isinstance(exc, SystemExit) and exc.code in (None, 0):
            if sdk._has_output:
                result_value = sdk._output_value
            elif "result" in env:
                try:
                    json.dumps(env["result"])
                    result_value = env["result"]
                except TypeError as ser_exc:
                    error_text = _format_user_traceback(ser_exc)
        else:
            error_text = _format_user_traceback(exc)
    rpc.notify_finish(result_value, _LOG_BUF.getvalue(), _LOG_BUF.truncated, error_text)


if __name__ == "__main__":
    _main()
