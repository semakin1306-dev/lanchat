using System.ComponentModel;
using System.IO;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Input;
using LanChat.Desktop.Core;

namespace LanChat.Desktop;

public partial class MainWindow : Window
{
    private readonly DaemonClient _client;
    private readonly ChatViewModel _vm;
    private bool _atBottom = true;
    private int _dragDepth;

    public MainWindow(DaemonClient client, ChatViewModel vm)
    {
        _client = client;
        _vm = vm;
        InitializeComponent();
        DataContext = vm;

        _vm.Messages.CollectionChanged += (_, _) => { if (_atBottom) ScrollToEnd(); };
        Loaded += (_, _) => { ScrollToEnd(); Input.Focus(); };

        // ScrollViewer лежит внутри шаблона ListBox, добраться до него по
        // имени нельзя — слушаем всплывающее событие прокрутки.
        List.AddHandler(ScrollViewer.ScrollChangedEvent, new ScrollChangedEventHandler(OnScroll));
    }

    /// <summary>
    /// Пузырь появился на экране — только теперь тянем превью.
    ///
    /// Событие смены контекста, а не Loaded: при виртуализации контейнеры
    /// переиспользуются, и Loaded для них повторно не срабатывает.
    /// </summary>
    private void OnBubbleShown(object sender, DependencyPropertyChangedEventArgs e)
    {
        if (e.NewValue is MsgVm vm) _ = vm.EnsurePreviewAsync();
    }

    /// <summary>
    /// Закрытие окна завершает КЛИЕНТ, но не ядро.
    ///
    /// Прятать окно в фоне незачем: пока процесс жив, он держит WPF и
    /// сотню мегабайт. Обмен буфером и приём файлов делает ядро, оно
    /// остаётся в трее. Окно открывается снова из трея за долю секунды.
    /// </summary>
    protected override void OnClosed(EventArgs e)
    {
        base.OnClosed(e);
        Application.Current.Shutdown();
    }

    private void ScrollToEnd()
    {
        if (_vm.Messages.Count == 0) return;
        // Через Dispatcher: сразу после добавления элемента раскладка ещё не
        // пересчитана, и прокрутка остановилась бы чуть выше конца.
        Dispatcher.BeginInvoke(new Action(() => List.ScrollIntoView(_vm.Messages[^1])),
            System.Windows.Threading.DispatcherPriority.ContextIdle);
    }

    private void OnScroll(object sender, ScrollChangedEventArgs e)
    {
        if (e.ViewportHeight <= 0) return;
        // Запас, чтобы инерция колеса не читалась как «ушёл читать историю».
        _atBottom = e.VerticalOffset >= e.ExtentHeight - e.ViewportHeight - 60;
    }

    // ---------- отправка ----------

    private async void OnSend(object sender, RoutedEventArgs e) => await SendTextAsync();

    private async void OnInputKey(object sender, KeyEventArgs e)
    {
        if (e.Key != Key.Enter) return;
        if ((Keyboard.Modifiers & ModifierKeys.Shift) != 0) return;  // перенос строки
        e.Handled = true;
        await SendTextAsync();
    }

    private async Task SendTextAsync()
    {
        var text = Input.Text.Trim();
        if (text.Length == 0) return;
        Input.Clear();
        try
        {
            var r = await _client.SendTextAsync(text);
            Status(r.Delivered > 0
                ? ""
                : _vm.Online ? "отправлено, но никто не принял" : "соседей нет онлайн");
        }
        catch (Exception ex) { Status(ex.Message); }
    }

    private async void OnSendClipboard(object sender, RoutedEventArgs e)
    {
        try
        {
            var r = await _client.SendClipboardAsync();
            Status(r.Delivered > 0 ? "буфер отправлен" : "буфер отправлен, соседей нет онлайн");
        }
        catch (Exception ex) { Status(ex.Message); }
    }

    // ---------- вытащить файл из чата ----------

    private Point _pressAt;
    private bool _dragged;

    /// <summary>
    /// Идёт ли перетаскивание НАШЕГО файла наружу.
    ///
    /// Нужно потому, что окно одновременно принимает файлы: без этого флага
    /// собственный файл, протащенный над окном, показывал бы приглашение
    /// «отпустите — отправлю», а брошенный обратно — уехал бы соседям
    /// второй раз.
    /// </summary>
    private bool _draggingOut;

    private void OnBubbleDown(object sender, MouseButtonEventArgs e)
    {
        _pressAt = e.GetPosition(this);
        _dragged = false;
    }

    /// <summary>
    /// Начинает перетаскивание в другую программу.
    ///
    /// Событие ПРЕДварительное (tunneling), а не всплывающее: всплывающее
    /// MouseMove до пузыря может не дойти, если его пометит обработанным
    /// кто-то по дороге — список, полоса прокрутки, сам TextBlock. Предварительное
    /// приходит раньше всех и от чужой обработки не зависит.
    ///
    /// Порог смещения обязателен: без него любое дрожание руки во время
    /// щелчка превращалось бы в перетаскивание, и клик перестал бы работать.
    /// Значения берём системные — те же, по которым тащит проводник.
    /// </summary>
    private void OnBubbleMove(object sender, MouseEventArgs e)
    {
        if (_dragged || e.LeftButton != MouseButtonState.Pressed) return;
        if (sender is not FrameworkElement fe || fe.Tag is not MsgVm m) return;
        if (!m.CanDragOut) { DragLog($"пропуск: тащить нечего (файл={m.IsFile})"); return; }

        var p = e.GetPosition(this);
        if (Math.Abs(p.X - _pressAt.X) < SystemParameters.MinimumHorizontalDragDistance &&
            Math.Abs(p.Y - _pressAt.Y) < SystemParameters.MinimumVerticalDragDistance) return;

        var data = BuildDragData(m);
        if (data is null) { DragLog("пропуск: нечего положить в объект данных"); return; }

        // Ставим ДО начала перетаскивания: DoDragDrop не возвращает
        // управление, пока пользователь не отпустит кнопку.
        _dragged = true;
        _draggingOut = true;
        try
        {
            // ТОЛЬКО Copy, и для текста тоже.
            //
            // Разрешать Move нельзя: перенос обязывает источник удалить
            // оригинал, а удалять нам нечего — сообщение остаётся в ленте.
            // Приёмник, которому дали выбор, выбирал именно Move (видно в
            // журнале), после чего операция считалась выполненной, и текст не
            // вставлялся никуда. Файлу Move запрещён по другой причине:
            // проводник УНЁС бы принятый файл из папки приёма вместо копии.
            DragLog($"старт: {(m.IsFile ? "файл" : $"текст {m.Text.Length} симв.")}, " +
                    $"форматы = [{string.Join(", ", data.GetFormats())}]");
            var result = DragDrop.DoDragDrop(fe, data, DragDropEffects.Copy);
            DragLog($"конец: приёмник вернул {result}");
            if (result == DragDropEffects.None) Status("принимающая программа не взяла");
        }
        catch (Exception ex)
        {
            DragLog("ОШИБКА: " + ex);
            Status(ex.Message);
        }
        finally
        {
            _draggingOut = false;
            _dragDepth = 0;
            DropHint.Visibility = Visibility.Collapsed;
        }
    }

    /// <summary>
    /// Что именно уедет в принимающую программу.
    ///
    /// Текст кладётся ОДНИМ вызовом под UnicodeText, и этого достаточно:
    /// WPF сам достраивает к нему ANSI-вариант Text и StringFormat, потому
    /// что autoConvert включён по умолчанию. Раньше здесь стояли два вызова
    /// SetText подряд, чтобы «добавить» ANSI руками, — они записывали одну и
    /// ту же строку дважды и, судя по всему, ломали объект целиком: текст не
    /// принимала ни одна программа, включая обычное текстовое поле.
    ///
    /// Файлу хватает FileDrop: путь и есть путь.
    /// </summary>
    private DataObject? BuildDragData(MsgVm m)
    {
        if (m.IsFile)
        {
            if (!m.CanReveal) return null;
            if (File.Exists(m.FilePath)) return new DataObject(DataFormats.FileDrop, new[] { m.FilePath });
            Status("файла больше нет на диске");
            return null;
        }

        var text = m.Text;
        return text.Length == 0 ? null : new DataObject(DataFormats.UnicodeText, text);
    }

    /// <summary>
    /// Запись хода перетаскивания в журнал рядом с журналом ядра.
    ///
    /// Жест нельзя воспроизвести без живой мыши, поэтому единственный способ
    /// понять, где обрывается цепочка — записать её шаги там, где их видно
    /// после попытки: не начался жест, не собрались данные или приёмник
    /// отказался. Пишется только во время перетаскивания, лента не трогается.
    /// </summary>
    private static void DragLog(string line)
    {
        try
        {
            var dir = Path.Combine(
                Environment.GetFolderPath(Environment.SpecialFolder.ApplicationData), "lanchat");
            Directory.CreateDirectory(dir);
            var path = Path.Combine(dir, "client.log");

            // Простейшая ротация, как у журнала ядра: записи вспомогательные,
            // история прошлых недель ценности не имеет, а расти без предела
            // файл в профиле пользователя не должен.
            var info = new FileInfo(path);
            if (info.Exists && info.Length > 256 * 1024) info.Delete();

            File.AppendAllText(path,
                $"{DateTime.Now:HH:mm:ss} перетаскивание {line}{Environment.NewLine}");
        }
        catch
        {
            // Диагностика не имеет права ронять то, что диагностирует.
        }
    }

    // ---------- клик по сообщению ----------

    private async void OnBubbleClick(object sender, MouseButtonEventArgs e)
    {
        // Перетаскивание кончается отпусканием кнопки, то есть тем же
        // событием, что и щелчок. Без этой проверки каждый вынос файла
        // заодно открывал бы папку.
        if (_dragged) { _dragged = false; return; }
        if (sender is not FrameworkElement fe || fe.Tag is not MsgVm m) return;
        try
        {
            if (m.CanCopy)
            {
                // Через ядро, а не Clipboard.SetText: иначе наблюдатель
                // ядра примет это за новое копирование пользователя и
                // разошлёт текст обратно по сети.
                await _client.CopyAsync(m.Id);
                Status("скопировано в буфер обмена");
            }
            else if (m.CanReveal)
            {
                await _client.RevealAsync(m.Id);
            }
        }
        catch (Exception ex) { Status(ex.Message); }
    }

    // ---------- перетаскивание файлов ----------

    protected override void OnDragEnter(DragEventArgs e)
    {
        if (_draggingOut) return;
        _dragDepth++;
        if (e.Data.GetDataPresent(DataFormats.FileDrop)) DropHint.Visibility = Visibility.Visible;
    }

    protected override void OnDragLeave(DragEventArgs e)
    {
        if (_draggingOut) return;
        if (--_dragDepth <= 0) { _dragDepth = 0; DropHint.Visibility = Visibility.Collapsed; }
    }

    protected override void OnDragOver(DragEventArgs e)
    {
        // Свой же файл, который человек тащит наружу, окно принимать не
        // должно: отпустив его над чатом, он отправил бы файл соседям ещё раз.
        e.Effects = !_draggingOut && e.Data.GetDataPresent(DataFormats.FileDrop)
            ? DragDropEffects.Copy : DragDropEffects.None;
        e.Handled = true;
    }

    protected override async void OnDrop(DragEventArgs e)
    {
        if (_draggingOut) return;
        _dragDepth = 0;
        DropHint.Visibility = Visibility.Collapsed;
        if (e.Data.GetData(DataFormats.FileDrop) is not string[] paths || paths.Length == 0) return;

        _vm.Uploading = true;
        _vm.UploadProgress = 0;
        Status($"отправляю {paths.Length} файл(ов)…");
        try
        {
            var progress = new Progress<double>(v => _vm.UploadProgress = v);
            var r = await _client.SendFilesAsync(paths, progress);
            Status(r.Delivered > 0 ? "файлы доставлены" : "файлы отправлены, соседей нет онлайн");
        }
        catch (Exception ex) { Status(ex.Message); }
        finally
        {
            _vm.Uploading = false;
            _vm.UploadProgress = 0;
        }
    }

    // ---------- прочее ----------

    private void OnSettings(object sender, RoutedEventArgs e)
    {
        if (_vm.State is null) { Status("состояние ещё не загружено"); return; }
        var w = new SettingsWindow(_client, _vm) { Owner = this };
        w.ShowDialog();
    }

    private CancellationTokenSource? _statusCts;

    public void Status(string text)
    {
        _vm.Status = text;
        _statusCts?.Cancel();
        if (text.Length == 0) return;
        _statusCts = new CancellationTokenSource();
        var token = _statusCts.Token;
        Task.Delay(4000, token).ContinueWith(t =>
        {
            if (!t.IsCanceled) Dispatcher.Invoke(() => { if (_vm.Status == text) _vm.Status = ""; });
        }, TaskScheduler.Default);
    }
}
