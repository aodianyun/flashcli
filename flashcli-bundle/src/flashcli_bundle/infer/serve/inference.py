"""Inference admission: a bounded FIFO task queue with N execution slots.

Every gated task (a synchronous request, a streaming response, a background
response, or a bundle-declared custom route) enters the same queue. A task that
can start immediately takes a slot; otherwise it waits for its turn. A full
queue rejects with ``GpuQueueFullError``; a timed-out waiter rejects with
``GpuBusyError``. The queue is only used from the serve event loop.
"""

from __future__ import annotations

import asyncio
import inspect
import os
import threading
from collections import deque
from collections.abc import AsyncIterator, Awaitable, Callable
from typing import Any, TypeVar

T = TypeVar("T")

_loop_holder: InferenceLoop | None = None
_loop_init = threading.Lock()

BUSY_MESSAGE = "The engine is busy with another request; retry after it finishes."
QUEUE_FULL_MESSAGE = (
    "The engine inference queue is full; retry after other requests finish."
)


class GpuBusyError(Exception):
    """Raised when the inference slot cannot be acquired within the wait budget."""


class GpuQueueFullError(GpuBusyError):
    """Raised when the bounded inference wait queue is full."""


def default_busy_timeout_sec() -> float:
    raw = os.environ.get("FLASHCLI_SERVE_BUSY_TIMEOUT_SEC", "30")
    try:
        return max(0.0, float(raw))
    except ValueError:
        return 30.0


def default_queue_max() -> int:
    raw = os.environ.get("FLASHCLI_SERVE_QUEUE_MAX", "16")
    try:
        return max(0, int(raw))
    except ValueError:
        return 16


class InferenceLoop:
    """One persistent background event loop for FlashRT async engines (Qwen Lock)."""

    def __init__(self) -> None:
        self._loop: asyncio.AbstractEventLoop | None = None
        self._thread: threading.Thread | None = None
        self._ready = threading.Event()

    @property
    def loop(self) -> asyncio.AbstractEventLoop:
        if self._loop is None:
            raise RuntimeError("InferenceLoop not started")
        return self._loop

    def start(self) -> None:
        if self._thread is not None:
            return

        def _thread_main() -> None:
            loop = asyncio.new_event_loop()
            asyncio.set_event_loop(loop)
            self._loop = loop
            self._ready.set()
            loop.run_forever()

        self._thread = threading.Thread(
            target=_thread_main,
            name="flashcli-inference-loop",
            daemon=True,
        )
        self._thread.start()
        if not self._ready.wait(timeout=60.0):
            raise RuntimeError("InferenceLoop failed to start within 60s")

    async def run(self, coro: Awaitable[T]) -> T:
        self.start()
        fut = asyncio.run_coroutine_threadsafe(coro, self.loop)
        return await asyncio.wrap_future(fut)


def get_inference_loop() -> InferenceLoop:
    global _loop_holder
    with _loop_init:
        if _loop_holder is None:
            _loop_holder = InferenceLoop()
            _loop_holder.start()
        return _loop_holder


class _Waiter:
    __slots__ = ("request_id", "future")

    def __init__(self, request_id: str, loop: asyncio.AbstractEventLoop) -> None:
        self.request_id = request_id
        self.future = loop.create_future()


class InferenceGate:
    """Bounded FIFO task queue shared by every gated route.

    ``limit`` is ``serve.concurrency``; at most that many tasks hold a slot at
    once. Waiting tasks keep their FIFO position but do not hold a slot. The
    queue is a single event-loop queue: callers must submit from the loop that
    runs the serve app (async handlers and ``submit_background`` callers do).
    """

    def __init__(
        self,
        *,
        limit: int = 1,
        busy_timeout: float | None = None,
        queue_max: int | None = None,
    ) -> None:
        self.limit = max(1, int(limit))
        self.queue_max = (
            default_queue_max() if queue_max is None else max(0, int(queue_max))
        )
        self._busy_timeout = (
            busy_timeout if busy_timeout is not None else default_busy_timeout_sec()
        )
        self._active = 0
        self._waiters: deque[_Waiter] = deque()
        self._holders: list[str] = []
        self._closed = False
        self._in_flight = 0
        self._draining = False
        self._idle_waiters: list[asyncio.Future[None]] = []

    def _notify_state(self) -> None:
        if not self._idle_waiters:
            return
        waiters = self._idle_waiters
        self._idle_waiters = []
        for waiter in waiters:
            if not waiter.done():
                waiter.set_result(None)

    async def wait_idle(self, timeout: float) -> bool:
        """Wait until no request, slot, or queued task remains, or timeout."""
        loop = asyncio.get_running_loop()
        deadline = loop.time() + max(0.0, timeout)
        while not self.idle:
            remaining = deadline - loop.time()
            if remaining <= 0:
                return False
            waiter: asyncio.Future[None] = loop.create_future()
            self._idle_waiters.append(waiter)
            try:
                await asyncio.wait_for(waiter, remaining)
            except asyncio.TimeoutError:
                return self.idle
            finally:
                try:
                    self._idle_waiters.remove(waiter)
                except ValueError:
                    pass
        return True

    @property
    def is_busy(self) -> bool:
        return self._active > 0

    @property
    def active_tasks(self) -> int:
        return self._active

    @property
    def queue_depth(self) -> int:
        return len(self._waiters)

    @property
    def in_flight_requests(self) -> int:
        return self._in_flight

    @property
    def idle(self) -> bool:
        """True when no request (gated or not) and no task is in the host."""
        return self._in_flight == 0 and self._active == 0 and not self._waiters

    @property
    def state(self) -> str:
        if self._draining:
            return "draining"
        return "idle" if self.idle else "busy"

    @property
    def busy_holder(self) -> str | None:
        return ", ".join(self._holders) if self._holders else None

    def enter_request(self) -> None:
        self._in_flight += 1
        self._notify_state()

    def exit_request(self) -> None:
        if self._in_flight > 0:
            self._in_flight -= 1
        self._notify_state()

    def begin_drain(self) -> None:
        """Stop accepting new HTTP requests; in-flight work continues."""
        self._draining = True
        self._notify_state()

    def resume(self) -> None:
        self._draining = False
        self._notify_state()

    def _take_slot(self, request_id: str) -> None:
        self._active += 1
        self._holders.append(request_id)
        self._notify_state()

    def _release_slot(self, request_id: str | None) -> None:
        if self._active <= 0:
            return
        if request_id is None:
            if self._holders:
                self._holders.pop()
        else:
            try:
                self._holders.remove(request_id)
            except ValueError:
                pass
        self._active -= 1
        self._grant_waiters()
        self._notify_state()

    def _grant_waiters(self) -> None:
        while self._active < self.limit and self._waiters:
            waiter = self._waiters.popleft()
            if waiter.future.done():
                continue
            self._take_slot(waiter.request_id)
            waiter.future.set_result(None)

    def _reserve(
        self,
        request_id: str,
        *,
        wait: bool,
    ) -> _Waiter | None:
        """Take a slot immediately or enqueue one waiter.

        Runs synchronously (no awaits), so the bookkeeping is atomic on the
        serve event loop. Returns ``None`` when a slot was taken.
        """
        try:
            asyncio.get_running_loop()
        except RuntimeError:
            raise RuntimeError(
                "InferenceGate must be used from the serve event loop; "
                "offload blocking work to a worker instead of calling it from a thread"
            ) from None
        if self._closed:
            raise GpuBusyError("The serve host is shutting down.")
        if self._active < self.limit and not self._waiters:
            self._take_slot(request_id)
            return None
        if not wait:
            raise GpuBusyError(BUSY_MESSAGE)
        if self.queue_max and self.queue_depth >= self.queue_max:
            raise GpuQueueFullError(QUEUE_FULL_MESSAGE)
        loop = asyncio.get_running_loop()
        waiter = _Waiter(request_id, loop)
        self._waiters.append(waiter)
        self._notify_state()
        return waiter

    def _drop_waiter(self, waiter: _Waiter) -> None:
        try:
            self._waiters.remove(waiter)
        except ValueError:
            pass
        if waiter.future.done() and not waiter.future.cancelled():
            # Granted concurrently with the timeout/cancel: give the slot back.
            self._release_slot(waiter.request_id)
        else:
            self._notify_state()

    async def acquire(
        self,
        request_id: str,
        *,
        wait: bool | None = None,
        timeout: float | None = None,
    ) -> None:
        """Acquire one slot.

        ``wait=None`` follows ``FLASHCLI_SERVE_BUSY_TIMEOUT_SEC``: a positive
        value queues the task up to that long; ``0`` rejects immediately.
        ``wait=True`` queues even when the configured timeout is zero; ``timeout``
        bounds that wait (``None`` waits until a slot is free).
        """
        if wait is None:
            if self._busy_timeout <= 0:
                wait = False
            else:
                wait = True
                if timeout is None:
                    timeout = self._busy_timeout
        waiter = self._reserve(request_id, wait=wait)
        if waiter is None:
            return
        try:
            if timeout is None:
                await waiter.future
            else:
                await asyncio.wait_for(waiter.future, timeout)
        except asyncio.TimeoutError:
            self._drop_waiter(waiter)
            raise GpuBusyError(BUSY_MESSAGE) from None
        except asyncio.CancelledError:
            self._drop_waiter(waiter)
            raise

    def release(self, request_id: str | None = None) -> None:
        """Release one slot. Safe to call once per successful acquire."""
        self._release_slot(request_id)

    async def run(
        self,
        request_id: str,
        coro: Awaitable[T],
        *,
        wait: bool | None = None,
        timeout: float | None = None,
    ) -> T:
        """Run one task on the inference loop while holding a slot."""
        try:
            await self.acquire(request_id, wait=wait, timeout=timeout)
        except BaseException:
            # The caller built the coroutine before we knew the slot was refused.
            if inspect.iscoroutine(coro):
                coro.close()
            raise
        try:
            return await get_inference_loop().run(coro)
        finally:
            self.release(request_id)

    def submit_background(
        self,
        request_id: str,
        coro_factory: Callable[[], Awaitable[T]],
    ) -> asyncio.Task[T]:
        """Reserve a queue position now and run the task in the background.

        The queue position is taken at submission (not when the task happens to
        be scheduled), so a job keeps its FIFO order with synchronous requests.
        The task holds the slot only while it runs; the caller gets the HTTP
        response immediately. Raises ``GpuQueueFullError`` when the queue is
        full, before the job is accepted.
        """
        waiter = self._reserve(request_id, wait=True)

        async def runner() -> T:
            acquired = False
            try:
                if waiter is not None:
                    await waiter.future
                acquired = True
                return await get_inference_loop().run(coro_factory())
            finally:
                if acquired:
                    self.release(request_id)
                elif waiter is not None:
                    self._drop_waiter(waiter)

        return asyncio.create_task(runner())

    async def shutdown(self, timeout: float = 10.0) -> None:
        """Refuse new tasks and wait for running ones to finish (bounded)."""
        self._closed = True
        while self._waiters:
            waiter = self._waiters.popleft()
            waiter.future.cancel()
        loop = asyncio.get_running_loop()
        deadline = loop.time() + max(0.0, timeout)
        while self._active > 0 and loop.time() < deadline:
            await asyncio.sleep(0.05)


async def run_on_inference_loop(coro: Awaitable[T]) -> T:
    return await get_inference_loop().run(coro)


async def iter_on_inference_loop(
    factory: Callable[[], AsyncIterator[T]],
) -> AsyncIterator[T]:
    """Run an async chunk iterator on the dedicated inference loop."""
    inf = get_inference_loop()
    main_loop = asyncio.get_running_loop()
    queue: asyncio.Queue[tuple[str, Any]] = asyncio.Queue()

    async def produce() -> None:
        try:
            async for item in factory():
                await asyncio.wrap_future(
                    asyncio.run_coroutine_threadsafe(
                        queue.put(("item", item)), main_loop
                    )
                )
            await asyncio.wrap_future(
                asyncio.run_coroutine_threadsafe(
                    queue.put(("done", None)), main_loop
                )
            )
        except asyncio.CancelledError:
            raise
        except Exception as exc:
            await asyncio.wrap_future(
                asyncio.run_coroutine_threadsafe(
                    queue.put(("error", exc)), main_loop
                )
            )

    produce_fut = asyncio.run_coroutine_threadsafe(produce(), inf.loop)
    try:
        while True:
            kind, payload = await queue.get()
            if kind == "item":
                yield payload
            elif kind == "done":
                break
            elif kind == "error":
                raise payload
    finally:
        if not produce_fut.done():
            produce_fut.cancel()
        # Wait for producer teardown (closes sync GPU stream on client disconnect).
        try:
            await asyncio.wrap_future(produce_fut)
        except asyncio.CancelledError:
            pass
        except Exception:
            pass
