using System.Windows;
using LanChat.Desktop.Core;

namespace LanChat.Desktop;

public partial class SettingsWindow : Window
{
    private readonly DaemonClient _client;
    private readonly ChatViewModel _vm;

    public SettingsWindow(DaemonClient client, ChatViewModel vm)
    {
        _client = client;
        _vm = vm;
        InitializeComponent();

        var s = vm.State!;
        FName.Text = s.Name;
        FSecret.Text = s.Secret;
        FDir.Text = s.DownloadDir;
        FAuto.IsChecked = s.AutoSync;
        FBeep.IsChecked = s.Beep;
        // Автозапуск спрашиваем у ядра: в трее сидит оно, и при входе в
        // систему подниматься должно оно.
        _ = LoadAutostartAsync();
    }

    private async Task LoadAutostartAsync()
    {
        try { FAutostart.IsChecked = await _client.GetAutostartAsync(); }
        catch { FAutostart.IsEnabled = false; }
    }

    private void OnCopySecret(object sender, RoutedEventArgs e)
    {
        // Код сети кладём в буфер напрямую — это единственное место, где
        // так можно: строка короткая и заведомо своя, а ядро в этот момент
        // всё равно разошлёт её как обычное копирование, если автосинк включён.
        // Ничего страшного: код сети и так одинаков на всех узлах.
        try
        {
            Clipboard.SetText(FSecret.Text);
            Err.Text = "Код скопирован — вставьте его на втором компьютере";
        }
        catch (Exception ex) { Err.Text = ex.Message; }
    }

    private async void OnOpenDir(object sender, RoutedEventArgs e)
    {
        try { await _client.OpenDownloadsAsync(); }
        catch (Exception ex) { Err.Text = ex.Message; }
    }

    private async void OnSave(object sender, RoutedEventArgs e)
    {
        BtnSave.IsEnabled = false;
        try
        {
            var st = await _client.SaveSettingsAsync(
                FName.Text.Trim(), FSecret.Text.Trim(), FDir.Text.Trim(),
                FAuto.IsChecked == true, FBeep.IsChecked == true);
            _vm.SetState(st);
            if (FAutostart.IsEnabled) await _client.SetAutostartAsync(FAutostart.IsChecked == true);
            Close();
        }
        catch (Exception ex)
        {
            Err.Text = ex.Message;
            BtnSave.IsEnabled = true;
        }
    }

    private async void OnClear(object sender, RoutedEventArgs e)
    {
        if (MessageBox.Show("Очистить историю сообщений?", "LanChat",
                MessageBoxButton.YesNo, MessageBoxImage.Question) != MessageBoxResult.Yes) return;
        try
        {
            await _client.ClearAsync();
            _vm.Reset(Array.Empty<Msg>());
            Close();
        }
        catch (Exception ex) { Err.Text = ex.Message; }
    }

    private async void OnQuit(object sender, RoutedEventArgs e)
    {
        if (MessageBox.Show(
                "Остановить LanChat на этом компьютере?\n\n" +
                "Обмен буфером и файлами прекратится до следующего запуска.",
                "LanChat", MessageBoxButton.YesNo, MessageBoxImage.Question) != MessageBoxResult.Yes) return;
        try
        {
            await _client.QuitAsync();
        }
        catch
        {
            // Ядро могло закрыть соединение раньше, чем ответило, — это не беда.
        }
        Application.Current.Shutdown();
    }
}
