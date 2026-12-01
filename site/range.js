const form = document.querySelector("#range-form");
const button = document.querySelector("#send");
const status = document.querySelector("#status");
const result = document.querySelector("#result");
const fields = {
    range: document.querySelector("#range"),
    code: document.querySelector("#http-status"),
    contentRange: document.querySelector("#content-range"),
    received: document.querySelector("#received"),
};

form.addEventListener("submit", async (event) => {
    event.preventDefault();
    result.hidden = true;
    const offset = form.elements.namedItem("offset").valueAsNumber;
    const length = form.elements.namedItem("length").valueAsNumber;
    const end = offset + length - 1;
    if (!Number.isSafeInteger(offset) || !Number.isSafeInteger(end) || offset < 0 ||
        !Number.isInteger(length) || length < 1 || length > 65536) {
        status.textContent = "Укажи целый начальный байт и размер от 1 до 65 536 байт.";
        return;
    }

    const range = "bytes=" + offset + "-" + end;
    const controller = new AbortController();
    const timer = setTimeout(() => controller.abort(), 10000);
    status.textContent = "Запрашиваю фрагмент…";
    button.disabled = true;
    try {
        const response = await fetch("/lab/demo.mp4", {
            headers: { Range: range },
            cache: "no-store",
            signal: controller.signal,
        });
        const receivedRange = response.headers.get("Content-Range");
        fields.range.textContent = range;
        fields.code.textContent = String(response.status);
        fields.contentRange.textContent = receivedRange || "—";
        fields.received.textContent = "—";
        result.hidden = false;
        if (response.status !== 206) {
            await response.body?.cancel();
            status.textContent = "Сервер вернул статус " + response.status + ".";
            return;
        }

        const bounds = /^bytes (\d+)-(\d+)\/(\d+)$/.exec(receivedRange || "");
        const first = Number(bounds?.[1]);
        const last = Number(bounds?.[2]);
        const total = Number(bounds?.[3]);
        const bodyLength = Number(response.headers.get("Content-Length"));
        if (first !== offset || !Number.isSafeInteger(last) || !Number.isSafeInteger(total) ||
            last < first || last > end || total <= last || bodyLength !== last - first + 1) {
            await response.body?.cancel();
            status.textContent = "Ответ 206 содержит неожиданный диапазон.";
            return;
        }
        const data = await response.arrayBuffer();
        fields.received.textContent = data.byteLength + " байт";
        status.textContent = data.byteLength === bodyLength ? "" : "Размер полученных данных отличается от заголовка.";
    } catch (error) {
        status.textContent = error.name === "AbortError" ? "Сервер не ответил вовремя." : "Запрос завершился ошибкой.";
    } finally {
        clearTimeout(timer);
        button.disabled = false;
    }
});
