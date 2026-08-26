using System.Text.Json.Serialization;

namespace LanChat.Desktop.Core;

// Модели повторяют docs/api.md. Имена полей заданы явно: ядро отдаёт
// snake_case, и полагаться на угадывание тут нельзя — молчаливо
// неразобранное поле выглядит как «функция не работает».

public sealed class Msg
{
    [JsonPropertyName("id")] public string Id { get; set; } = "";
    [JsonPropertyName("from_id")] public string FromId { get; set; } = "";
    [JsonPropertyName("from")] public string From { get; set; } = "";
    [JsonPropertyName("kind")] public string Kind { get; set; } = "text";
    [JsonPropertyName("text")] public string? Text { get; set; }

    [JsonPropertyName("file_name")] public string? FileName { get; set; }
    [JsonPropertyName("file_size")] public long FileSize { get; set; }
    [JsonPropertyName("path")] public string? Path { get; set; }

    [JsonPropertyName("pending")] public bool Pending { get; set; }
    [JsonPropertyName("received")] public long Received { get; set; }
    [JsonPropertyName("failed")] public bool Failed { get; set; }

    [JsonPropertyName("ts")] public long Ts { get; set; }
    [JsonPropertyName("auto")] public bool Auto { get; set; }
    [JsonPropertyName("mine")] public bool Mine { get; set; }

    public bool IsFile => Kind == "file";
    public DateTime Time => DateTimeOffset.FromUnixTimeMilliseconds(Ts).LocalDateTime;
}

public sealed class Peer
{
    [JsonPropertyName("id")] public string Id { get; set; } = "";
    [JsonPropertyName("name")] public string Name { get; set; } = "";
    [JsonPropertyName("addr")] public string Addr { get; set; } = "";
    [JsonPropertyName("online")] public bool Online { get; set; }
}

public sealed class State
{
    [JsonPropertyName("id")] public string Id { get; set; } = "";
    [JsonPropertyName("name")] public string Name { get; set; } = "";
    [JsonPropertyName("secret")] public string Secret { get; set; } = "";
    [JsonPropertyName("auto_sync")] public bool AutoSync { get; set; }
    [JsonPropertyName("beep")] public bool Beep { get; set; }
    [JsonPropertyName("download_dir")] public string DownloadDir { get; set; } = "";
    [JsonPropertyName("peer_port")] public int PeerPort { get; set; }
    [JsonPropertyName("peers")] public List<Peer> Peers { get; set; } = new();

    public IEnumerable<Peer> OnlinePeers => Peers.Where(p => p.Online);
}

public sealed class StateResponse
{
    [JsonPropertyName("state")] public State State { get; set; } = new();
    [JsonPropertyName("history")] public List<Msg> History { get; set; } = new();
    [JsonPropertyName("autostart")] public bool Autostart { get; set; }
}

public sealed class Event
{
    [JsonPropertyName("type")] public string Type { get; set; } = "";
    [JsonPropertyName("msg")] public Msg? Msg { get; set; }
    [JsonPropertyName("peers")] public List<Peer>? Peers { get; set; }
    [JsonPropertyName("state")] public State? State { get; set; }
}

public sealed class SendResult
{
    [JsonPropertyName("delivered")] public int Delivered { get; set; }
    [JsonPropertyName("files")] public int Files { get; set; }
}

public sealed class AutostartResult
{
    [JsonPropertyName("on")] public bool On { get; set; }
}

public sealed class ApiError
{
    [JsonPropertyName("error")] public string Error { get; set; } = "";
}

/// <summary>Ошибка, текст которой ядро написало для показа человеку.</summary>
public sealed class DaemonException : Exception
{
    public DaemonException(string message) : base(message) { }
}
