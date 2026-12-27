from sqlalchemy import String, Integer, Float, Boolean, JSON, Text
from sqlalchemy.orm import Mapped, mapped_column
from app.core.db import Base


class MonitorTarget(Base):
    __tablename__ = "monitor_targets"
    node_id: Mapped[str] = mapped_column(String(255), primary_key=True)
    enabled: Mapped[bool] = mapped_column(Boolean, default=False)
    requested: Mapped[bool] = mapped_column(Boolean, default=False)
    interval: Mapped[int] = mapped_column(Integer, default=300)
    objective: Mapped[str] = mapped_column(Text, default="서비스 실패와 자원 부족을 감시")
    actor: Mapped[str] = mapped_column(String(128), default="")
    next_due: Mapped[float] = mapped_column(Float, default=0)
    lease_until: Mapped[float] = mapped_column(Float, default=0)
    token: Mapped[str] = mapped_column(String(64), default="")
    phase: Mapped[str] = mapped_column(String(32), default="idle")
    latest: Mapped[dict] = mapped_column(JSON, default=dict)


class MonitorRun(Base):
    __tablename__ = "monitor_runs"
    id: Mapped[str] = mapped_column(String(64), primary_key=True)
    node_id: Mapped[str] = mapped_column(String(255), index=True)
    started: Mapped[float] = mapped_column(Float, index=True)
    finished: Mapped[float] = mapped_column(Float, default=0)
    actor: Mapped[str] = mapped_column(String(128))
    result: Mapped[dict] = mapped_column(JSON, default=dict)
