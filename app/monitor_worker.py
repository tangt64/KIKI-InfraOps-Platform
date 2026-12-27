"""Run separately: python -m app.monitor_worker. Same DB/env as web app."""
import argparse
import time
from app.services.monitoring import MonitorWorker


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--once", action="store_true", help="Process at most one due target")
    args = parser.parse_args()
    worker = MonitorWorker()
    while True:
        worker.tick()
        if args.once: return
        time.sleep(3)


if __name__ == "__main__":
    main()
