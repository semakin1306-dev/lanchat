using System.IO;
using System.Net;
using System.Net.Http;
using System.Net.Http.Headers;
using System.Text;
using System.Text.Json;

namespace LanChat.Desktop.Core;

/// <summary>
/// Клиент локального API ядра. См. docs/api.md.
///
/// Важное правило, которое легко нарушить: текст кладётся в буфер обмена
/// ТОЛЬКО через <see cref="CopyAsync"/>. Если записать буфер средствами
/// самого приложения, наблюдатель ядра увидит это как новое копирование
/// пользователя и разошлёт по сети — сообщение уедет обратно отправителю.
/// Эхо подавляется лишь для того, что ядро записало само.
/// </summary>
public sealed class DaemonClient
{
    public const int DefaultPort = 8848;

    private readonly HttpClient _http;
    private readonly HttpClient _stream;

    public int Port { get; }
    public Uri BaseUri { get; }

    public DaemonClient(int port = DefaultPort)
    {
        Port = port;
        BaseUri = new Uri($"http://127.0.0.1:{port}/");

        _http = new HttpClient { BaseAddress = BaseUri, Timeout = TimeSpan.FromMinutes(30) };
        // Отдельный клиент для потока событий: у него не должно быть
        // таймаута вовсе, иначе соединение будет рваться раз в N минут
        // и клиент начнёт терять события на переподключениях.
        _stream = new HttpClient { BaseAddress = BaseUri, Timeout = Timeout.InfiniteTimeSpan };
    }

    private static readonly JsonSerializerOptions Json = new()
    {
        PropertyNameCaseInsensitive = true
    };

    // ---------- запросы ----------

    private static async Task<T> ReadAsync<T>(HttpResponseMessage resp) where T : new()
    {
        var body = await resp.Content.ReadAsStringAsync();
        if (!resp.IsSuccessStatusCode)
        {
            // Сообщения ядра написаны для человека — показываем как есть.
            var err = TryParse<ApiError>(body);
            throw new DaemonException(
                string.IsNullOrWhiteSpace(err?.Error) ? $"ядро ответило {(int)resp.StatusCode}" : err!.Error);
        }
        return TryParse<T>(body) ?? new T();
    }

    private static T? TryParse<T>(string body)
    {
        if (string.IsNullOrWhiteSpace(body)) return default;
        try { return JsonSerializer.Deserialize<T>(body, Json); }
        catch (JsonException) { return default; }
    }

    private async Task<T> PostAsync<T>(string path, object? payload = null) where T : new()
    {
        var content = new StringContent(
            JsonSerializer.Serialize(payload ?? new { }), Encoding.UTF8, "application/json");
        return await ReadAsync<T>(await _http.PostAsync(path, content));
    }

    /// <summary>Отвечает ли по этому адресу именно наше ядро.</summary>
    public async Task<bool> PingAsync(CancellationToken ct = default)
    {
        try
        {
            using var cts = CancellationTokenSource.CreateLinkedTokenSource(ct);
            cts.CancelAfter(TimeSpan.FromMilliseconds(800));
            var resp = await _http.GetAsync("api/ping", cts.Token);
            if (!resp.IsSuccessStatusCode) return false;
            using var doc = JsonDocument.Parse(await resp.Content.ReadAsStringAsync(cts.Token));
            return doc.RootElement.TryGetProperty("app", out var app) && app.GetString() == "lanchat";
        }
        catch { return false; }
    }

    public async Task<StateResponse> GetStateAsync()
        => await ReadAsync<StateResponse>(await _http.GetAsync("api/state"));

    public Task<SendResult> SendTextAsync(string text) => PostAsync<SendResult>("api/send", new { text });

    public Task<SendResult> SendClipboardAsync() => PostAsync<SendResult>("api/send-clip");

    public Task CopyAsync(string id) => PostAsync<SendResult>("api/copy", new { id });

    public Task RevealAsync(string id) => PostAsync<SendResult>("api/reveal", new { id });

    public Task OpenDownloadsAsync() => PostAsync<SendResult>("api/open-downloads");

    public Task ClearAsync() => PostAsync<SendResult>("api/clear");

    public Task QuitAsync() => PostAsync<SendResult>("api/quit");

    /// <summary>
    /// Автозапуском ведает ЯДРО, а не клиент: в трее сидит оно, и при
    /// входе в систему подниматься должно оно же. Клиент — только окно.
    /// </summary>
    public async Task<bool> GetAutostartAsync()
        => (await ReadAsync<AutostartResult>(await _http.GetAsync("api/autostart"))).On;

    public async Task<bool> SetAutostartAsync(bool on)
        => (await PostAsync<AutostartResult>("api/autostart", new { on })).On;

    public async Task<State> SaveSettingsAsync(string name, string secret, string downloadDir, bool autoSync, bool beep)
    {
        var r = await PostAsync<StateResponse>("api/settings", new
        {
            name,
            secret,
            download_dir = downloadDir,
            auto_sync = autoSync,
            beep
        });
        return r.State;
    }

    public Uri FileUri(string id) => new(BaseUri, $"api/file?id={Uri.EscapeDataString(id)}");

    // ---------- отправка файлов ----------

    /// <summary>
    /// Отправляет файлы одним запросом. progress получает долю 0..1 —
    /// гигабайт по Wi-Fi едет минутами, и без индикатора это выглядит
    /// как зависание.
    /// </summary>
    public async Task<SendResult> SendFilesAsync(IEnumerable<string> paths, IProgress<double>? progress, CancellationToken ct = default)
    {
        var files = paths.Where(File.Exists).ToList();
        if (files.Count == 0) throw new DaemonException("нечего отправлять");

        long total = files.Sum(p => new FileInfo(p).Length);
        long sent = 0;

        using var form = new MultipartFormDataContent();
        var streams = new List<Stream>();
        try
        {
            foreach (var p in files)
            {
                var fs = File.OpenRead(p);
                streams.Add(fs);
                var part = new ProgressStreamContent(fs, written =>
                {
                    var done = Interlocked.Add(ref sent, written);
                    if (total > 0) progress?.Report(Math.Min(1.0, (double)done / total));
                });
                part.Headers.ContentType = new MediaTypeHeaderValue("application/octet-stream");
                form.Add(part, "file", Path.GetFileName(p));
            }
            return await ReadAsync<SendResult>(await _http.PostAsync("api/send-file", form, ct));
        }
        finally
        {
            foreach (var s in streams) s.Dispose();
        }
    }

    // ---------- поток событий ----------

    /// <summary>
    /// Читает поток событий, пока не отменят. Возвращается только при
    /// обрыве — вызывающая сторона сама решает, когда переподключаться.
    /// </summary>
    public async Task ListenAsync(Action<Event> onEvent, CancellationToken ct)
    {
        using var req = new HttpRequestMessage(HttpMethod.Get, "api/events");
        req.Headers.Accept.Add(new MediaTypeWithQualityHeaderValue("text/event-stream"));

        using var resp = await _stream.SendAsync(req, HttpCompletionOption.ResponseHeadersRead, ct);
        resp.EnsureSuccessStatusCode();

        using var stream = await resp.Content.ReadAsStreamAsync(ct);
        using var reader = new StreamReader(stream, Encoding.UTF8);

        while (!ct.IsCancellationRequested)
        {
            var line = await reader.ReadLineAsync(ct);
            if (line is null) return;              // ядро закрыло поток
            if (line.Length == 0) continue;        // разделитель событий
            if (line[0] == ':') continue;          // пустышка «я жив»
            if (!line.StartsWith("data: ", StringComparison.Ordinal)) continue;

            var ev = TryParse<Event>(line[6..]);
            if (ev is not null) onEvent(ev);
        }
    }
}

/// <summary>Содержимое запроса, сообщающее о ходе передачи.</summary>
internal sealed class ProgressStreamContent : HttpContent
{
    private readonly Stream _source;
    private readonly Action<long> _written;

    public ProgressStreamContent(Stream source, Action<long> written)
    {
        _source = source;
        _written = written;
    }

    protected override async Task SerializeToStreamAsync(Stream target, TransportContext? context)
    {
        var buffer = new byte[64 * 1024];
        int read;
        while ((read = await _source.ReadAsync(buffer)) > 0)
        {
            await target.WriteAsync(buffer.AsMemory(0, read));
            _written(read);
        }
    }

    protected override bool TryComputeLength(out long length)
    {
        length = _source.CanSeek ? _source.Length : 0;
        return _source.CanSeek;
    }
}
