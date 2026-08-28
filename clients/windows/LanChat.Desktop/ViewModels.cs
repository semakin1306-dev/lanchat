using System.Collections.ObjectModel;
using System.ComponentModel;
using System.IO;
using System.Net.Http;
using System.Runtime.CompilerServices;
using System.Windows;
using System.Windows.Media;
using System.Windows.Media.Imaging;
using LanChat.Desktop.Core;

namespace LanChat.Desktop;

public abstract class Observable : INotifyPropertyChanged
{
    public event PropertyChangedEventHandler? PropertyChanged;

    protected void Set<T>(ref T field, T value, [CallerMemberName] string? name = null)
    {
        if (EqualityComparer<T>.Default.Equals(field, value)) return;
        field = value;
        PropertyChanged?.Invoke(this, new PropertyChangedEventArgs(name!));
    }

    protected void Raise([CallerMemberName] string? name = null)
        => PropertyChanged?.Invoke(this, new PropertyChangedEventArgs(name!));
}

/// <summary>Одно сообщение в ленте.</summary>
public sealed class MsgVm : Observable
{
    private static readonly HttpClient Http = new() { Timeout = TimeSpan.FromMinutes(2) };

    public string Id { get; }
    private Msg _m;

    public MsgVm(Msg m, DaemonClient client)
    {
        Id = m.Id;
        _m = m;
        _client = client;
        // Превью здесь НЕ грузим. В ленте до 300 сообщений и под сотню
        // файлов; загрузка в конструкторе означала бы скачать и раскодировать
        // их все разом. Картинка тянется, когда пузырь попал на экран.
    }

    private readonly DaemonClient _client;

    /// <summary>
    /// Обновляет сообщение на месте. Ядро присылает одно и то же id
    /// несколько раз: файл сначала «принимается», потом принят.
    /// </summary>
    public void Update(Msg m)
    {
        var wasPending = _m.Pending;
        _m = m;
        foreach (var p in new[] { nameof(Author), nameof(TimeText), nameof(IsMine), nameof(ShowAutoTag),
                                  nameof(IsText), nameof(IsFile), nameof(Text), nameof(FileName),
                                  nameof(FileNote), nameof(FileIcon), nameof(ShowProgress),
                                  nameof(ProgressValue), nameof(ProgressText), nameof(Hint),
                                  nameof(Align), nameof(CanReveal), nameof(CanCopy), nameof(IsMono) })
            Raise(p);

        // Превью грузим, когда файл дошёл: у недокачанного его ещё нет.
        if (wasPending && !m.Pending) { _previewTried = false; _ = EnsurePreviewAsync(); }
    }

    public string Author => _m.Mine ? "вы" : _m.From;
    public bool IsMine => _m.Mine;
    public string TimeText => _m.Time.Date == DateTime.Today
        ? _m.Time.ToString("HH:mm")
        : _m.Time.ToString("dd.MM HH:mm");
    public bool ShowAutoTag => _m.Auto;
    public HorizontalAlignment Align => _m.Mine ? HorizontalAlignment.Right : HorizontalAlignment.Left;

    public bool IsText => !_m.IsFile;
    public bool IsFile => _m.IsFile;
    public string Text => _m.Text ?? "";

    /// <summary>Моноширинный шрифт для команд, путей и JSON — их так читают.</summary>
    public bool IsMono
    {
        get
        {
            var t = Text.Trim();
            if (t.Length is 0 or > 400) return false;
            return t.StartsWith("http", StringComparison.OrdinalIgnoreCase)
                || t.StartsWith('{') || t.StartsWith('[')
                || t.StartsWith("ssh ") || t.StartsWith("sudo ") || t.StartsWith("git ")
                || t.StartsWith("cd ") || t.StartsWith("bash ") || t.StartsWith("systemctl ")
                || (t.Length > 2 && t[1] == ':' && t[2] == '\\');
        }
    }

    public string FileName => _m.FileName ?? "файл";

    public string FileIcon => _m.Failed ? "⚠" : _m.Pending ? "⏳" : IsImage ? "🖼" : "📎";

    public string FileNote
    {
        get
        {
            var size = FormatSize(_m.FileSize);
            if (_m.Failed) return $"{size} · обрыв при приёме";
            if (_m.Pending) return $"{size} · принимается…";
            return string.IsNullOrEmpty(_m.Path) ? $"{size} · отправлен" : $"{size} · принят";
        }
    }

    public bool ShowProgress => _m.Pending;
    public double ProgressValue => _m.FileSize > 0
        ? Math.Min(100.0, _m.Received * 100.0 / _m.FileSize) : 0;
    public string ProgressText => _m.FileSize > 0
        ? $"{FormatSize(_m.Received)} из {FormatSize(_m.FileSize)} · {ProgressValue:F0}%"
        : FormatSize(_m.Received);

    public bool CanReveal => _m.IsFile && !_m.Pending && !_m.Failed && !string.IsNullOrEmpty(_m.Path);
    public bool CanCopy => !_m.IsFile;

    /// <summary>
    /// Путь к файлу на этом диске. Пуст у отправленных: копии на диске нет.
    /// </summary>
    public string FilePath => _m.Path ?? "";

    /// <summary>
    /// Можно ли вытащить содержимое из чата наружу — файл или текст.
    ///
    /// Существование файла здесь НЕ проверяется: свойство читается на каждом
    /// движении мыши над лентой, а обращение к диску на такой частоте —
    /// заметный налог. Проверка стоит там, где перетаскивание начинается.
    /// </summary>
    public bool CanDragOut => CanReveal || (!_m.IsFile && Text.Length > 0);

    public string Hint
    {
        get
        {
            if (_m.Pending) return "";
            if (_m.Failed) return "Файл не дошёл целиком — попросите отправить снова";
            if (_m.IsFile) return CanReveal ? "Перетащите наружу · клик — открыть папку" : "Файл ушёл соседям";
            return "Перетащите наружу · клик — в буфер обмена";
        }
    }

    private bool IsImage
    {
        get
        {
            var n = (_m.FileName ?? "").ToLowerInvariant();
            return n.EndsWith(".png") || n.EndsWith(".jpg") || n.EndsWith(".jpeg")
                || n.EndsWith(".gif") || n.EndsWith(".webp") || n.EndsWith(".bmp");
        }
    }

    private ImageSource? _preview;
    public ImageSource? Preview { get => _preview; private set => Set(ref _preview, value); }
    public bool HasPreview => _preview is not null;

    /// <summary>
    /// Тянет превью и сразу уменьшает его при декодировании.
    ///
    /// DecodePixelWidth здесь принципиален: снимок экрана 4K в полном
    /// разрешении занял бы в памяти под 30 МБ, а вся эта затея с нативным
    /// клиентом начата ради памяти.
    /// </summary>
    private bool _previewTried;

    public async Task EnsurePreviewAsync()
    {
        if (_previewTried) return;
        _previewTried = true;
        if (!IsImage || _m.Pending || _m.Failed || string.IsNullOrEmpty(_m.Path)) return;
        try
        {
            var bytes = await Http.GetByteArrayAsync(_client.FileUri(Id));
            var img = new BitmapImage();
            img.BeginInit();
            img.CacheOption = BitmapCacheOption.OnLoad;
            img.DecodePixelWidth = 460;
            img.StreamSource = new MemoryStream(bytes);
            img.EndInit();
            img.Freeze();
            Application.Current?.Dispatcher.Invoke(() =>
            {
                Preview = img;
                Raise(nameof(HasPreview));
            });
        }
        catch
        {
            // Превью — украшение. Не вышло — сообщение всё равно на месте.
        }
    }

    public static string FormatSize(long n)
    {
        if (n <= 0) return "0 Б";
        string[] u = { "Б", "КБ", "МБ", "ГБ" };
        double v = n;
        var i = 0;
        while (v >= 1024 && i < u.Length - 1) { v /= 1024; i++; }
        return i == 0 ? $"{v:F0} {u[i]}" : $"{v:F1} {u[i]}";
    }
}

/// <summary>Состояние окна чата.</summary>
public sealed class ChatViewModel : Observable
{
    private readonly DaemonClient _client;
    private readonly Dictionary<string, MsgVm> _index = new();

    public ObservableCollection<MsgVm> Messages { get; } = new();

    public ChatViewModel(DaemonClient client) => _client = client;

    private string _peersText = "поиск…";
    public string PeersText { get => _peersText; set => Set(ref _peersText, value); }

    private bool _online;
    public bool Online { get => _online; set { Set(ref _online, value); Raise(nameof(Alone)); } }

    public bool Alone => !_online;

    private bool _autoSync;
    public bool AutoSync { get => _autoSync; set { Set(ref _autoSync, value); Raise(nameof(SyncText)); } }

    public string SyncText => _autoSync
        ? "Автосинк буфера включён"
        : "Автосинк выключен";

    private string _status = "";
    public string Status { get => _status; set => Set(ref _status, value); }

    private double _uploadProgress;
    public double UploadProgress { get => _uploadProgress; set => Set(ref _uploadProgress, value); }

    private bool _uploading;
    public bool Uploading { get => _uploading; set => Set(ref _uploading, value); }

    public State? State { get; private set; }

    public void SetState(State s)
    {
        State = s;
        AutoSync = s.AutoSync;
        SetPeers(s.Peers);
    }

    public void SetPeers(IEnumerable<Peer> peers)
    {
        var on = peers.Where(p => p.Online).Select(p => p.Name).ToList();
        Online = on.Count > 0;
        PeersText = on.Count > 0 ? string.Join(", ", on) : "никого не видно";
    }

    /// <summary>
    /// Кладёт сообщение в ленту либо ЗАМЕНЯЕТ существующее с тем же id.
    /// Ядро присылает обновления под тем же id — добавление вместо замены
    /// дало бы дубли на каждый тик прогресса приёма файла.
    /// </summary>
    public void Apply(Msg m)
    {
        if (_index.TryGetValue(m.Id, out var existing))
        {
            existing.Update(m);
            return;
        }
        var vm = new MsgVm(m, _client);
        _index[m.Id] = vm;
        Messages.Add(vm);

        while (Messages.Count > HistoryLimit)
        {
            _index.Remove(Messages[0].Id);
            Messages.RemoveAt(0);
        }
    }

    /// <summary>
    /// Сколько последних сообщений держит окно.
    ///
    /// Ядро хранит 300 — это его дело, история переживает перезапуск и
    /// лежит на диске. Окну столько не нужно: программа про «удобно
    /// передать», а не про переписку. Меньше сообщений — меньше моделей,
    /// привязок и превью в памяти.
    /// </summary>
    public const int HistoryLimit = 60;

    public void Reset(IEnumerable<Msg> history)
    {
        Messages.Clear();
        _index.Clear();
        foreach (var m in history.TakeLast(HistoryLimit)) Apply(m);
    }
}
