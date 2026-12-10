import argparse
import json
import re
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from threading import Lock


BOARD_HTML = Path(__file__).with_suffix(".html").read_bytes()
TASK_NAMES = [
    "접근성 검사",
    "로그 수집",
    "모바일 레이아웃 확인",
    "검색 정확도 점검",
    "도움말 문구 검토",
    "폼 오류 메시지 확인",
    "브라우저 실행 기록 정리",
    "릴리스 노트 초안",
]


class TaskBoard:
    def __init__(self):
        self.lock = Lock()
        self.tasks = [
            {"id": index, "title": title, "done": index in (2, 5)}
            for index, title in enumerate(TASK_NAMES, 1)
        ]
        self.activity = []

    def snapshot(self):
        with self.lock:
            return {
                "tasks": [task.copy() for task in self.tasks],
                "activity": self.activity[:],
            }

    def add(self, title):
        with self.lock:
            if any(task["title"] == title for task in self.tasks):
                return False
            self.tasks.append({"id": len(self.tasks) + 1, "title": title, "done": False})
            self.activity.insert(0, f"{title} · 추가됨")
            return True

    def complete(self, task_id):
        with self.lock:
            for task in self.tasks:
                if task["id"] == task_id:
                    if not task["done"]:
                        task["done"] = True
                        self.activity.insert(0, f'{task["title"]} · 완료됨')
                    return True
            return False


class BoardHandler(BaseHTTPRequestHandler):
    board = TaskBoard()

    def send_bytes(self, status, content_type, body):
        self.send_response(status)
        self.send_header("Content-Type", content_type)
        self.send_header("Content-Length", str(len(body)))
        self.send_header("Cache-Control", "no-store")
        self.end_headers()
        self.wfile.write(body)

    def send_json(self, status, result):
        self.send_bytes(
            status, "application/json; charset=utf-8",
            json.dumps(result, ensure_ascii=False).encode("utf-8"),
        )

    def do_GET(self):
        if self.path == "/":
            self.send_bytes(200, "text/html; charset=utf-8", BOARD_HTML)
        elif self.path == "/api/board":
            self.send_json(200, self.board.snapshot())
        elif self.path == "/favicon.ico":
            self.send_response(204)
            self.end_headers()
        else:
            self.send_json(404, {"error": "요청한 주소를 찾을 수 없습니다."})

    def do_POST(self):
        if self.path == "/api/tasks":
            try:
                size = int(self.headers.get("Content-Length", "0"))
                if not 0 < size <= 1024:
                    raise ValueError
                payload = json.loads(self.rfile.read(size))
                title = payload.get("title") if isinstance(payload, dict) else None
                if not isinstance(title, str) or not 1 <= len(title.strip()) <= 60:
                    raise ValueError
            except (ValueError, UnicodeError):
                self.send_json(400, {"error": "작업 이름을 1자에서 60자 사이로 입력하세요."})
                return
            if not self.board.add(title.strip()):
                self.send_json(409, {"error": "같은 이름의 작업이 있습니다."})
                return
            self.send_json(201, self.board.snapshot())
            return

        match = re.fullmatch(r"/api/tasks/(\d{1,8})/complete", self.path)
        if match and self.board.complete(int(match[1])):
            self.send_json(200, self.board.snapshot())
        else:
            self.send_json(404, {"error": "작업을 찾을 수 없습니다."})


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description="Run the local Playwright task board")
    parser.add_argument("--port", type=int, default=8767)
    options = parser.parse_args()
    with ThreadingHTTPServer(("127.0.0.1", options.port), BoardHandler) as server:
        print(f"Task board listening at http://127.0.0.1:{server.server_port}/", flush=True)
        server.serve_forever()
