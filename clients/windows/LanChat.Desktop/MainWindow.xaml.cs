using System.ComponentModel;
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

    // ---------- клик по сообщению ----------

    private async void OnBubbleClick(object sender, MouseButtonEventArgs e)
    {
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
        _dragDepth++;
        if (e.Data.GetDataPresent(DataFormats.FileDrop)) DropHint.Visibility = Visibility.Visible;
    }

    protected override void OnDragLeave(DragEventArgs e)
    {
        if (--_dragDepth <= 0) { _dragDepth = 0; DropHint.Visibility = Visibility.Collapsed; }
    }

    protected override void OnDragOver(DragEventArgs e)
    {
        e.Effects = e.Data.GetDataPresent(DataFormats.FileDrop) ? DragDropEffects.Copy : DragDropEffects.None;
        e.Handled = true;
    }

    protected override async void OnDrop(DragEventArgs e)
    {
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
