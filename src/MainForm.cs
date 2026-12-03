using System;
using System.Collections.Generic;
using System.Diagnostics;
using System.Drawing;
using System.IO;
using System.Text;
using System.Threading;
using System.Windows.Forms;

namespace WebAIFreeNative {

    public sealed partial class MainForm : Form {
        private sealed class ProviderOption {
            public string Id;
            public string Label;
            public string DefaultModel;
            public string[] Models;
            public override string ToString() { return Label; }
        }

        private static readonly ProviderOption[] PreviewCatalog = new ProviderOption[] {
            new ProviderOption { Id = "deepseek", Label = "DeepSeek", DefaultModel = "deepseek-v4-flash", Models = new[] { "deepseek-v4-flash", "deepseek-v4-pro", "deepseek-v4-vision" } },
            new ProviderOption { Id = "qwen", Label = "Qwen", DefaultModel = "qwen3.7-plus", Models = new[] { "qwen3.7-plus", "qwen3.8-max", "qwen3.7-max", "qwen3-coder-plus" } },
            new ProviderOption { Id = "chatgpt", Label = "ChatGPT", DefaultModel = "chatgpt-web", Models = new[] { "chatgpt-web", "gpt-5.5-instant", "gpt-5.6-sol-medium" } },
            new ProviderOption { Id = "claude", Label = "Claude", DefaultModel = "claude-web", Models = new[] { "claude-web", "claude-3-7-sonnet", "claude-3-5-sonnet" } },
            new ProviderOption { Id = "gemini", Label = "Gemini", DefaultModel = "gemini-web", Models = new[] { "gemini-web", "gemini-2.5-pro", "gemini-2.5-flash" } },
            new ProviderOption { Id = "grok", Label = "Grok", DefaultModel = "grok-web", Models = new[] { "grok-web", "grok-3", "grok-3-reasoner" } },
            new ProviderOption { Id = "mistral", Label = "Mistral", DefaultModel = "mistral-web", Models = new[] { "mistral-web", "mistral-large", "mistral-le-chat" } }
        };

        private readonly CoreBridge _bridge;
        private readonly bool _preview;
        private readonly bool _startInTray;
        private bool _allowClose;
        private bool _applyingSnapshot;
        private int _busyCount;
        private bool IsBusy { get { return _busyCount > 0; } }

        private NotifyIcon _tray;
        private System.Windows.Forms.Timer _refreshTimer;

        private Panel _fluentPages;
        private Panel[] _pageControls;
        private string[] _pageNames;
        private string[] _pageDescriptions;
        private readonly List<FluentButton> _navigation = new List<FluentButton>();
        private Label _fluentHeading;
        private Label _fluentSubtitle;
        private Label _nativeStatus;
        private LinkLabel _themeLink;
        private LinkLabel _updateLink;
        private string _themeMode;

        // Page 0: Providers
        private FluentAppList _providerList;
        private Label _heroSummary;
        private ComboBox _browserPrefBox;
        private Label _selectedProviderLabel;
        private Label _providerDetailLabel;
        private FluentButton _loginBtn;
        private FluentButton _verifyBtn;
        private FluentButton _logoutBtn;

        // Page 1: Chat / Verify
        private ComboBox _chatProviderBox;
        private ComboBox _chatModelBox;
        private CheckBox _chatThinkingBox;
        private CheckBox _chatSearchBox;
        private TextBox _chatTranscript;
        private TextBox _chatPromptBox;
        private FluentButton _chatSendBtn;
        private FluentButton _chatStopBtn;

        // Page 2: API & Keys
        private Label _apiStatusLabel;
        private FluentButton _apiToggleBtn;
        private TextBox _apiPortBox;
        private CheckBox _apiLanBox;
        private TextBox _apiKeyBox;
        private CheckBox _apiKeyRevealBox;
        private TextBox _apiExampleBox;

        // Page 3: Journal
        private TextBox _journalBox;
        private int _currentPageIndex;

        // Page 4: Diagnostics
        private Label _diagApiLabel;
        private Label _diagBrowserLabel;
        private Label _diagVaultLabel;
        private TextBox _diagJsonBox;

        // Page 5: Recovery
        private TextBox _recoveryBox;

        public MainForm() : this(null, false, false) { }

        public MainForm(string initialPage, bool startInTray, bool preview) {
            _preview = preview;
            _startInTray = startInTray;
            if (!preview) {
                _bridge = new CoreBridge();
                try {
                    _bridge.Start(Brand.DataDir);
                } catch (Exception ex) {
                    Logger.Log("Core startup failed: " + ex.Message);
                    MessageBox.Show(
                        "Не удалось запустить локальное ядро webaifree-core.exe:\r\n" + ex.Message,
                        Brand.Name,
                        MessageBoxButtons.OK,
                        MessageBoxIcon.Warning);
                }
            }

            BuildFluentUi();
            if (!_preview) {
                SetupTray();
                SetupTimer();
            }
            LoadInitialState();
            if (!string.IsNullOrEmpty(initialPage)) {
                SelectPageById(initialPage);
            }
            if (_startInTray) {
                WindowState = FormWindowState.Minimized;
                ShowInTaskbar = false;
                Visible = false;
            }
        }

        private static void PreventAccidentalScroll(ComboBox cb) {
            if (cb == null) return;
            cb.MouseWheel += delegate(object s, MouseEventArgs e) {
                var box = s as ComboBox;
                if (box != null && !box.DroppedDown) {
                    var hm = e as HandledMouseEventArgs;
                    if (hm != null) hm.Handled = true;
                }
            };
        }

        private Label FluentLabel(string text, float size, bool bold) {
            return new Label {
                Text = text,
                AutoSize = true,
                ForeColor = bold ? FluentTheme.Text : FluentTheme.Muted,
                Font = new Font("Segoe UI", size, bold ? FontStyle.Bold : FontStyle.Regular),
                Margin = new Padding(0, 0, 0, 2)
            };
        }

        private void BuildFluentUi() {
            _themeMode = _preview ? "light" : FluentTheme.ReadMode();
            FluentTheme.SetMode(_themeMode);
            DoubleBuffered = true;
            SetStyle(ControlStyles.ResizeRedraw | ControlStyles.AllPaintingInWmPaint, true);
            Text = Brand.Name + " — локальный AI-шлюз v2";
            Icon = Brand.LoadIcon();
            Font = new Font("Segoe UI", 9.5f);
            ForeColor = FluentTheme.Text;
            BackColor = FluentTheme.Background;
            AutoScaleMode = AutoScaleMode.Dpi;
            FormBorderStyle = FormBorderStyle.Sizable;
            StartPosition = FormStartPosition.CenterScreen;
            MinimumSize = new Size(880, 600);
            ClientSize = new Size(1040, 700);

            var shell = new FluentLayout { Dock = DockStyle.Fill, ColumnCount = 2, RowCount = 1, BackColor = BackColor };
            shell.ColumnStyles.Add(new ColumnStyle(SizeType.Absolute, 218));
            shell.ColumnStyles.Add(new ColumnStyle(SizeType.Percent, 100));
            shell.RowStyles.Add(new RowStyle(SizeType.Percent, 100));
            Controls.Add(shell);

            var sidebar = new FluentLayout {
                Dock = DockStyle.Fill,
                ColumnCount = 1,
                RowCount = 3,
                Padding = new Padding(14, 18, 12, 14),
                BackColor = FluentTheme.Sidebar
            };
            sidebar.ColumnStyles.Add(new ColumnStyle(SizeType.Percent, 100));
            sidebar.RowStyles.Add(new RowStyle(SizeType.AutoSize));
            sidebar.RowStyles.Add(new RowStyle(SizeType.Percent, 100));
            sidebar.RowStyles.Add(new RowStyle(SizeType.AutoSize));
            shell.Controls.Add(sidebar, 0, 0);

            var brandHeader = new FluentLayout {
                Dock = DockStyle.Top,
                AutoSize = true,
                ColumnCount = 2,
                RowCount = 2,
                BackColor = FluentTheme.Sidebar,
                Margin = new Padding(0, 0, 0, 12)
            };
            brandHeader.ColumnStyles.Add(new ColumnStyle(SizeType.Absolute, 42));
            brandHeader.ColumnStyles.Add(new ColumnStyle(SizeType.Percent, 100));
            brandHeader.RowStyles.Add(new RowStyle(SizeType.AutoSize));
            brandHeader.RowStyles.Add(new RowStyle(SizeType.AutoSize));
            var brandIcon = new PictureBox {
                Size = new Size(34, 34),
                Margin = new Padding(0, 4, 6, 0),
                SizeMode = PictureBoxSizeMode.Zoom,
                Image = Brand.LoadImage(),
                AccessibleName = "Логотип Dagami AI Free"
            };
            var brandName = FluentLabel("Dagami AI Free", 12.0f, true);
            brandName.Margin = Padding.Empty;
            var brandSub = FluentLabel(Brand.Subtitle, 8.5f, false);
            brandSub.Margin = new Padding(0, 1, 0, 0);
            brandHeader.Controls.Add(brandIcon, 0, 0);
            brandHeader.SetRowSpan(brandIcon, 2);
            brandHeader.Controls.Add(brandName, 1, 0);
            brandHeader.Controls.Add(brandSub, 1, 1);
            sidebar.Controls.Add(brandHeader, 0, 0);

            var nav = new FlowLayoutPanel { Dock = DockStyle.Fill, FlowDirection = FlowDirection.TopDown, WrapContents = false, Margin = Padding.Empty };
            sidebar.Controls.Add(nav, 0, 1);

            var footer = new FlowLayoutPanel { Dock = DockStyle.Top, AutoSize = true, FlowDirection = FlowDirection.TopDown, WrapContents = false, Margin = new Padding(0, 8, 0, 0) };
            _themeLink = new LinkLabel {
                Name = "AppearanceMenuLink",
                AutoSize = true,
                LinkColor = FluentTheme.Accent,
                Margin = new Padding(0, 0, 0, 6),
                AccessibleName = "Выбрать цветовую тему"
            };
            _themeLink.ContextMenuStrip = CreateThemeMenu();
            _themeLink.LinkClicked += delegate { _themeLink.ContextMenuStrip.Show(_themeLink, 0, _themeLink.Height); };
            footer.Controls.Add(_themeLink);

            _updateLink = new LinkLabel {
                Text = "Обновления · " + Brand.ReleaseTag,
                AutoSize = true,
                Font = new Font("Segoe UI", 8.5f),
                LinkColor = FluentTheme.Muted,
                LinkBehavior = LinkBehavior.HoverUnderline,
                Margin = new Padding(0, 0, 0, 6),
                AccessibleName = "Проверить обновления на GitHub"
            };
            _updateLink.LinkClicked += delegate { CheckUpdatesAsync(); };
            footer.Controls.Add(_updateLink);

            var recoveryQuickLink = new LinkLabel {
                Text = "Восстановление",
                AutoSize = true,
                LinkColor = FluentTheme.Muted,
                LinkBehavior = LinkBehavior.HoverUnderline,
                Margin = new Padding(0, 0, 0, 4),
                AccessibleName = "Открыть страницу восстановления"
            };
            recoveryQuickLink.LinkClicked += delegate { ShowFluentPage(5); };
            footer.Controls.Add(recoveryQuickLink);

            var repoLink = new LinkLabel {
                Text = "GitHub проекта",
                AutoSize = true,
                LinkColor = FluentTheme.Muted,
                LinkBehavior = LinkBehavior.HoverUnderline,
                AccessibleName = "Открыть репозиторий на GitHub"
            };
            repoLink.LinkClicked += delegate { OpenUrl(Brand.RepoUrl); };
            footer.Controls.Add(repoLink);
            sidebar.Controls.Add(footer, 0, 2);

            var main = new FluentLayout {
                Dock = DockStyle.Fill,
                Padding = new Padding(18, 16, 18, 8),
                ColumnCount = 1,
                RowCount = 3,
                BackColor = BackColor
            };
            main.ColumnStyles.Add(new ColumnStyle(SizeType.Percent, 100));
            main.RowStyles.Add(new RowStyle(SizeType.AutoSize));
            main.RowStyles.Add(new RowStyle(SizeType.Percent, 100));
            main.RowStyles.Add(new RowStyle(SizeType.Absolute, 26));
            shell.Controls.Add(main, 1, 0);

            var heading = new FlowLayoutPanel { Dock = DockStyle.Top, AutoSize = true, FlowDirection = FlowDirection.TopDown, WrapContents = false, Margin = new Padding(0, 0, 0, 10) };
            _fluentHeading = FluentLabel("Провайдеры", 20f, true);
            _fluentSubtitle = FluentLabel("Нативный шлюз без Node.js, Playwright и WebView2.", 9f, false);
            heading.Controls.Add(_fluentHeading);
            heading.Controls.Add(_fluentSubtitle);
            main.Controls.Add(heading, 0, 0);

            _fluentPages = new FluentPageHost { Dock = DockStyle.Fill, BackColor = BackColor };
            main.Controls.Add(_fluentPages, 0, 1);

            _nativeStatus = new Label {
                Dock = DockStyle.Fill,
                ForeColor = FluentTheme.Muted,
                TextAlign = ContentAlignment.MiddleLeft,
                AutoEllipsis = true,
                Font = new Font("Segoe UI", 8.5f),
                Text = "Готов к работе."
            };
            main.Controls.Add(_nativeStatus, 0, 2);

            Panel pProviders = BuildProvidersPage();
            Panel pChat = BuildChatPage();
            Panel pApi = BuildApiPage();
            Panel pJournal = BuildJournalPage();
            Panel pDiag = BuildDiagnosticsPage();
            Panel pRecovery = BuildRecoveryPage();

            _pageControls = new Panel[] { pProviders, pChat, pApi, pJournal, pDiag, pRecovery };
            _pageNames = new string[] { "Провайдеры", "Чат / Проверка", "API и ключи", "Журнал", "Диагностика", "Восстановление" };
            _pageDescriptions = new string[] {
                "Вход через ваш системный браузер и честная проверка генерации.",
                "Прямая проверка ответов выбранного провайдера и модели.",
                "Локальный OpenAI / Anthropic / Responses API сервер и ключ в DPAPI.",
                "Отредактированный журнал событий без утечки токенов и кук.",
                "Состояние loopback API, браузеров, хранилища DPAPI и --doctor.",
                "Сброс повреждённой конфигурации и профилей без потери данных."
            };

            for (int i = 0; i < _pageControls.Length; i++) {
                int idx = i;
                _pageControls[i].Visible = (i == 0);
                _fluentPages.Controls.Add(_pageControls[i]);
                var navBtn = new FluentButton {
                    Text = _pageNames[i],
                    NavigationGlyph = i,
                    Width = 188,
                    Height = 38,
                    Margin = new Padding(0, 0, 0, 4),
                    NavigationSelected = (i == 0),
                    BackColor = sidebar.BackColor
                };
                navBtn.Click += delegate { ShowFluentPage(idx); };
                _navigation.Add(navBtn);
                nav.Controls.Add(navBtn);
            }

            pProviders.BringToFront();
            bool dark = FluentTheme.IsDark;
            FluentTheme.Apply(this, dark);
            _themeLink.Text = "Тема: " + (_themeMode == "dark" ? "тёмная" : _themeMode == "light" ? "светлая" : "системная");
            HandleCreated += delegate { FluentTheme.ApplyWindowCaption(this); };
            Shown += delegate { FitProviderColumns(); };
            Resize += delegate {
                FitProviderColumns();
                if (_refreshTimer != null) {
                    if (WindowState == FormWindowState.Minimized) _refreshTimer.Stop();
                    else if (Visible && !_preview) _refreshTimer.Start();
                }
            };
            VisibleChanged += delegate {
                if (_refreshTimer != null) {
                    if (!Visible) _refreshTimer.Stop();
                    else if (!_preview) _refreshTimer.Start();
                }
            };
        }

        private Panel BuildProvidersPage() {
            var root = new FluentLayout { Dock = DockStyle.Fill, ColumnCount = 1, RowCount = 3, BackColor = BackColor };
            root.ColumnStyles.Add(new ColumnStyle(SizeType.Percent, 100));
            root.RowStyles.Add(new RowStyle(SizeType.Absolute, 124));
            root.RowStyles.Add(new RowStyle(SizeType.Percent, 100));
            root.RowStyles.Add(new RowStyle(SizeType.Absolute, 120));

            var hero = new FluentHero { Dock = DockStyle.Fill, Padding = new Padding(14, 10, 14, 10), Margin = new Padding(0, 0, 0, 8) };
            var heroRows = new FluentLayout { Dock = DockStyle.Fill, BackColor = Color.Transparent, ColumnCount = 2, RowCount = 3, Margin = Padding.Empty };
            heroRows.ColumnStyles.Add(new ColumnStyle(SizeType.Percent, 100));
            heroRows.ColumnStyles.Add(new ColumnStyle(SizeType.Absolute, 215));
            heroRows.RowStyles.Add(new RowStyle(SizeType.Absolute, 22));
            heroRows.RowStyles.Add(new RowStyle(SizeType.Absolute, 26));
            heroRows.RowStyles.Add(new RowStyle(SizeType.Percent, 100));

            var heroTitle = new Label {
                Text = "АВТОНОМНЫЙ ПРОКСИ DAGAMI AI FREE V2",
                Dock = DockStyle.Fill,
                ForeColor = Color.FromArgb(222, 233, 255),
                Font = new Font("Segoe UI", 8.5f, FontStyle.Bold),
                BackColor = Color.Transparent,
                Margin = Padding.Empty
            };
            _heroSummary = new Label {
                Name = "HeroSummaryLabel",
                Text = "Сохранённая сессия ≠ рабочая генерация. Проверьте ответ после входа.",
                Dock = DockStyle.Fill,
                ForeColor = Color.White,
                Font = new Font("Segoe UI", 9.5f),
                BackColor = Color.Transparent,
                AutoEllipsis = true,
                Margin = Padding.Empty
            };
            var verifyAllBtn = new FluentButton {
                Name = "VerifyAllProvidersButton",
                Text = "Проверить провайдеры",
                Primary = true,
                Dock = DockStyle.Fill,
                Margin = new Padding(8, 4, 0, 4),
                AccessibleName = "Проверить ответ у выбранного провайдера"
            };
            verifyAllBtn.Click += delegate { VerifySelectedProviderAsync(); };

            var browserRow = new FlowLayoutPanel { Dock = DockStyle.Fill, BackColor = Color.Transparent, WrapContents = false, Margin = Padding.Empty };
            var brLbl = new Label {
                Text = "Браузер для входа:",
                AutoSize = true,
                ForeColor = Color.FromArgb(233, 240, 255),
                BackColor = Color.Transparent,
                Margin = new Padding(0, 8, 8, 0)
            };
            _browserPrefBox = new ComboBox {
                Name = "BrowserPreferenceBox",
                DropDownStyle = ComboBoxStyle.DropDownList,
                Width = 195,
                Margin = new Padding(0, 4, 0, 0),
                AccessibleName = "Предпочитаемый системный браузер"
            };
            _browserPrefBox.Items.AddRange(new object[] { "auto", "brave", "chrome", "edge", "chromium" });
            _browserPrefBox.SelectedIndex = 0;
            PreventAccidentalScroll(_browserPrefBox);
            _browserPrefBox.SelectedIndexChanged += delegate { SaveBrowserPreferenceAsync(); };
            browserRow.Controls.Add(brLbl);
            browserRow.Controls.Add(_browserPrefBox);

            heroRows.Controls.Add(heroTitle, 0, 0);
            heroRows.Controls.Add(_heroSummary, 0, 1);
            heroRows.Controls.Add(verifyAllBtn, 1, 0);
            heroRows.SetRowSpan(verifyAllBtn, 2);
            heroRows.Controls.Add(browserRow, 0, 2);
            heroRows.SetColumnSpan(browserRow, 2);
            hero.Controls.Add(heroRows);
            root.Controls.Add(hero, 0, 0);

            var listCard = new FluentCard { Dock = DockStyle.Fill, Padding = new Padding(6), Margin = new Padding(0, 0, 0, 8) };
            _providerList = new FluentAppList {
                Name = "ProvidersListView",
                Dock = DockStyle.Fill,
                View = View.Details,
                BorderStyle = BorderStyle.None,
                FullRowSelect = true,
                HideSelection = false,
                MultiSelect = false,
                BackColor = FluentTheme.Surface,
                ForeColor = FluentTheme.Text,
                AccessibleName = "Список AI-провайдеров"
            };
            _providerList.Columns.Add("Провайдер", 150);
            _providerList.Columns.Add("Домен", 155);
            _providerList.Columns.Add("Состояние", 290);
            _providerList.SelectedIndexChanged += delegate { UpdateSelectedProviderActions(); };
            listCard.Controls.Add(_providerList);
            root.Controls.Add(listCard, 0, 1);

            var actionCard = new FluentCard { Dock = DockStyle.Fill, Padding = new Padding(12, 10, 12, 10), Margin = Padding.Empty };
            var actionRows = new FluentLayout { Dock = DockStyle.Fill, ColumnCount = 1, RowCount = 3, BackColor = FluentTheme.Surface };
            actionRows.ColumnStyles.Add(new ColumnStyle(SizeType.Percent, 100));
            actionRows.RowStyles.Add(new RowStyle(SizeType.Absolute, 26));
            actionRows.RowStyles.Add(new RowStyle(SizeType.Absolute, 42));
            actionRows.RowStyles.Add(new RowStyle(SizeType.Percent, 100));

            _selectedProviderLabel = FluentLabel("Выберите провайдера", 11f, true);
            _selectedProviderLabel.AutoSize = false;
            _selectedProviderLabel.Dock = DockStyle.Fill;
            actionRows.Controls.Add(_selectedProviderLabel, 0, 0);

            var btns = new FlowLayoutPanel { Name = "ProviderActionsRow", Dock = DockStyle.Fill, WrapContents = false, Margin = Padding.Empty };
            _loginBtn = new FluentButton { Name = "LoginProviderButton", Text = "Войти через браузер", Primary = true, Height = 34 };
            _loginBtn.FitWidth(185);
            _loginBtn.Click += delegate { LoginSelectedProviderAsync(); };
            _verifyBtn = new FluentButton { Name = "VerifyProviderButton", Text = "Проверить ответ", Height = 34 };
            _verifyBtn.FitWidth(155);
            _verifyBtn.Click += delegate { VerifySelectedProviderAsync(); };
            _logoutBtn = new FluentButton { Name = "LogoutProviderButton", Text = "Очистить сессию", Height = 34 };
            _logoutBtn.FitWidth(155);
            _logoutBtn.Click += delegate { LogoutSelectedProviderAsync(); };
            btns.Controls.Add(_loginBtn);
            btns.Controls.Add(_verifyBtn);
            btns.Controls.Add(_logoutBtn);
            actionRows.Controls.Add(btns, 0, 1);

            _providerDetailLabel = new Label {
                Name = "ProviderStatusDetailLabel",
                Dock = DockStyle.Fill,
                ForeColor = FluentTheme.Muted,
                AutoEllipsis = true,
                Text = "Логин использует ваш системный браузер в изолированном профиле приложения."
            };
            actionRows.Controls.Add(_providerDetailLabel, 0, 2);
            actionCard.Controls.Add(actionRows);
            root.Controls.Add(actionCard, 0, 2);

            return root;
        }

        private Panel BuildChatPage() {
            var root = new FluentLayout { Dock = DockStyle.Fill, ColumnCount = 1, RowCount = 4, BackColor = BackColor };
            root.ColumnStyles.Add(new ColumnStyle(SizeType.Percent, 100));
            root.RowStyles.Add(new RowStyle(SizeType.Absolute, 40));
            root.RowStyles.Add(new RowStyle(SizeType.Percent, 100));
            root.RowStyles.Add(new RowStyle(SizeType.Absolute, 68));
            root.RowStyles.Add(new RowStyle(SizeType.Absolute, 42));

            var topBar = new FlowLayoutPanel { Dock = DockStyle.Fill, WrapContents = false, Margin = Padding.Empty };
            _chatProviderBox = new ComboBox { Name = "ChatProviderCombo", DropDownStyle = ComboBoxStyle.DropDownList, Width = 135, Margin = new Padding(0, 6, 8, 0), AccessibleName = "Провайдер чата" };
            _chatModelBox = new ComboBox { Name = "ChatModelCombo", DropDownStyle = ComboBoxStyle.DropDownList, Width = 205, Margin = new Padding(0, 6, 10, 0), AccessibleName = "Модель чата" };
            _chatThinkingBox = new CheckBox { Name = "ChatThinkingCheck", Text = "Thinking", AutoSize = true, Margin = new Padding(0, 8, 8, 0) };
            _chatSearchBox = new CheckBox { Name = "ChatSearchCheck", Text = "Поиск", AutoSize = true, Margin = new Padding(0, 8, 0, 0) };
            for (int i = 0; i < PreviewCatalog.Length; i++) _chatProviderBox.Items.Add(PreviewCatalog[i]);
            _chatProviderBox.SelectedIndex = 0;
            SyncChatModels();
            _chatProviderBox.SelectedIndexChanged += delegate { SyncChatModels(); };
            PreventAccidentalScroll(_chatProviderBox);
            PreventAccidentalScroll(_chatModelBox);
            topBar.Controls.Add(_chatProviderBox);
            topBar.Controls.Add(_chatModelBox);
            topBar.Controls.Add(_chatThinkingBox);
            topBar.Controls.Add(_chatSearchBox);
            root.Controls.Add(topBar, 0, 0);

            var transcriptCard = new FluentCard { Dock = DockStyle.Fill, Padding = new Padding(12), Margin = new Padding(0, 0, 0, 8) };
            _chatTranscript = new TextBox {
                Name = "ChatTranscriptBox",
                Dock = DockStyle.Fill,
                Multiline = true,
                ReadOnly = true,
                ScrollBars = ScrollBars.Vertical,
                BorderStyle = BorderStyle.None,
                BackColor = FluentTheme.Surface,
                ForeColor = FluentTheme.Text,
                Font = new Font("Consolas", 9.5f),
                AccessibleName = "Вывод ответа модели",
                Text = _preview ? "Режим предпросмотра: выберите провайдера и модель, введите запрос и нажмите «Отправить»." : ""
            };
            transcriptCard.Controls.Add(_chatTranscript);
            root.Controls.Add(transcriptCard, 0, 1);

            _chatPromptBox = new TextBox {
                Name = "ChatPromptBox",
                Dock = DockStyle.Fill,
                Multiline = true,
                ScrollBars = ScrollBars.Vertical,
                BorderStyle = BorderStyle.FixedSingle,
                AccessibleName = "Поле запроса",
                Text = "Привет! Ответь одним словом: OK."
            };
            root.Controls.Add(_chatPromptBox, 0, 2);

            var chatBtns = new FlowLayoutPanel { Dock = DockStyle.Fill, WrapContents = false, Padding = new Padding(0, 6, 0, 0), Margin = Padding.Empty };
            _chatSendBtn = new FluentButton { Name = "ChatSendButton", Text = "Отправить", Primary = true, Height = 32 };
            _chatSendBtn.FitWidth(120);
            _chatSendBtn.Click += delegate { SendChatAsync(); };
            _chatStopBtn = new FluentButton { Name = "ChatStopButton", Text = "Остановить", Height = 32, Enabled = false };
            _chatStopBtn.FitWidth(115);
            _chatStopBtn.Click += delegate { if (_bridge != null) _bridge.CancelActiveChat(); };
            var clearBtn = new FluentButton { Text = "Очистить", Height = 32 };
            clearBtn.FitWidth(100);
            clearBtn.Click += delegate { _chatTranscript.Clear(); };
            var exportBtn = new FluentButton { Text = "Сохранить текст", Height = 32 };
            exportBtn.FitWidth(145);
            exportBtn.Click += delegate { SaveTextToFile(_chatTranscript.Text, "chat-output.txt"); };
            chatBtns.Controls.Add(_chatSendBtn);
            chatBtns.Controls.Add(_chatStopBtn);
            chatBtns.Controls.Add(clearBtn);
            chatBtns.Controls.Add(exportBtn);
            root.Controls.Add(chatBtns, 0, 3);

            return root;
        }

        private Panel BuildApiPage() {
            var scrollHost = new Panel { Dock = DockStyle.Fill, AutoScroll = true, BackColor = BackColor };
            var root = new FluentLayout { Dock = DockStyle.Top, AutoSize = true, ColumnCount = 1, RowCount = 2, BackColor = BackColor };
            root.ColumnStyles.Add(new ColumnStyle(SizeType.Percent, 100));
            root.RowStyles.Add(new RowStyle(SizeType.Absolute, 276));
            root.RowStyles.Add(new RowStyle(SizeType.Absolute, 140));
            scrollHost.Controls.Add(root);

            var card = new FluentCard { Dock = DockStyle.Fill, Padding = new Padding(14, 10, 14, 10), Margin = new Padding(0, 0, 0, 8) };
            var rows = new FluentLayout { Dock = DockStyle.Fill, ColumnCount = 2, RowCount = 6, BackColor = FluentTheme.Surface };
            rows.ColumnStyles.Add(new ColumnStyle(SizeType.Percent, 100));
            rows.ColumnStyles.Add(new ColumnStyle(SizeType.Absolute, 190));
            rows.RowStyles.Add(new RowStyle(SizeType.Absolute, 38));
            rows.RowStyles.Add(new RowStyle(SizeType.Absolute, 36));
            rows.RowStyles.Add(new RowStyle(SizeType.Absolute, 30));
            rows.RowStyles.Add(new RowStyle(SizeType.Absolute, 32));
            rows.RowStyles.Add(new RowStyle(SizeType.Absolute, 40));
            rows.RowStyles.Add(new RowStyle(SizeType.Absolute, 42));

            _apiStatusLabel = FluentLabel("Локальный API: http://127.0.0.1:4317/v1", 10.5f, true);
            _apiStatusLabel.Name = "ApiStatusLabel";
            _apiStatusLabel.AutoSize = false;
            _apiStatusLabel.Dock = DockStyle.Fill;
            _apiStatusLabel.TextAlign = ContentAlignment.MiddleLeft;
            rows.Controls.Add(_apiStatusLabel, 0, 0);
            _apiToggleBtn = new FluentButton { Name = "ApiToggleButton", Text = "Остановить API", Width = 170, Height = 32, Margin = new Padding(0, 2, 0, 2) };
            _apiToggleBtn.Click += delegate { ToggleApiAsync(); };
            rows.Controls.Add(_apiToggleBtn, 1, 0);

            var portPanel = new FlowLayoutPanel { Dock = DockStyle.Fill, WrapContents = false, Margin = Padding.Empty };
            portPanel.Controls.Add(new Label { Text = "Порт:", AutoSize = true, Margin = new Padding(0, 6, 6, 0) });
            _apiPortBox = new TextBox { Name = "ApiPortBox", Width = 80, Text = "4317", Margin = new Padding(0, 3, 12, 0), AccessibleName = "Порт локального API" };
            portPanel.Controls.Add(_apiPortBox);
            _apiLanBox = new CheckBox {
                Name = "ApiLanCheckBox",
                Text = "Разрешить LAN (0.0.0.0, только /v1/* по ключу)",
                AutoSize = true,
                Margin = new Padding(0, 5, 0, 0)
            };
            portPanel.Controls.Add(_apiLanBox);
            rows.Controls.Add(portPanel, 0, 1);
            rows.SetColumnSpan(portPanel, 2);

            var keyLbl = FluentLabel("API-ключ (хранится в Windows DPAPI):", 9.5f, true);
            rows.Controls.Add(keyLbl, 0, 2);
            rows.SetColumnSpan(keyLbl, 2);

            _apiKeyBox = new TextBox {
                Name = "ApiKeyTextBox",
                Dock = DockStyle.Fill,
                ReadOnly = true,
                UseSystemPasswordChar = true,
                BorderStyle = BorderStyle.FixedSingle,
                AccessibleName = "Секретный API-ключ",
                Text = _preview ? "wafa_preview_0000000000000000" : ""
            };
            rows.Controls.Add(_apiKeyBox, 0, 3);
            _apiKeyRevealBox = new CheckBox {
                Name = "ApiKeyRevealBox",
                Text = "Показать ключ",
                AutoSize = true,
                Margin = new Padding(8, 4, 0, 0)
            };
            _apiKeyRevealBox.CheckedChanged += delegate { _apiKeyBox.UseSystemPasswordChar = !_apiKeyRevealBox.Checked; };
            rows.Controls.Add(_apiKeyRevealBox, 1, 3);

            var keyBtns = new FlowLayoutPanel { Dock = DockStyle.Fill, WrapContents = false, Margin = new Padding(0, 2, 0, 0) };
            var copyKeyBtn = new FluentButton { Text = "Копировать ключ", Height = 32 };
            copyKeyBtn.FitWidth(150);
            copyKeyBtn.Click += delegate { if (!string.IsNullOrEmpty(_apiKeyBox.Text)) Clipboard.SetText(_apiKeyBox.Text); };
            var regenKeyBtn = new FluentButton { Text = "Перегенерировать", Height = 32 };
            regenKeyBtn.FitWidth(155);
            regenKeyBtn.Click += delegate { RegenerateKeyAsync(); };
            var saveApiBtn = new FluentButton { Name = "SaveApiSettingsButton", Text = "Сохранить настройки", Primary = true, Height = 32 };
            saveApiBtn.FitWidth(175);
            saveApiBtn.Click += delegate { SaveApiSettingsAsync(); };
            keyBtns.Controls.Add(copyKeyBtn);
            keyBtns.Controls.Add(regenKeyBtn);
            keyBtns.Controls.Add(saveApiBtn);
            rows.Controls.Add(keyBtns, 0, 4);
            rows.SetColumnSpan(keyBtns, 2);

            var note = new Label {
                Dock = DockStyle.Fill,
                ForeColor = FluentTheme.Muted,
                Text = "Панель управления (Control API) всегда изолирована на 127.0.0.1 с проверкой SID и токена через stdin."
            };
            rows.Controls.Add(note, 0, 5);
            rows.SetColumnSpan(note, 2);

            card.Controls.Add(rows);
            root.Controls.Add(card, 0, 0);

            var exampleCard = new FluentCard { Dock = DockStyle.Fill, Padding = new Padding(14, 10, 14, 10), Margin = Padding.Empty };
            _apiExampleBox = new TextBox {
                Dock = DockStyle.Fill,
                Multiline = true,
                ReadOnly = true,
                BorderStyle = BorderStyle.None,
                BackColor = FluentTheme.Surface,
                ForeColor = FluentTheme.Text,
                Font = new Font("Consolas", 9f),
                Text = "OPENAI_BASE_URL=http://127.0.0.1:4317/v1\r\nPOST /v1/chat/completions  |  POST /v1/responses  |  POST /v1/messages (Anthropic)"
            };
            exampleCard.Controls.Add(_apiExampleBox);
            root.Controls.Add(exampleCard, 0, 1);

            return scrollHost;
        }

        private Panel BuildJournalPage() {
            var card = new FluentCard { Dock = DockStyle.Fill, Padding = new Padding(12), Margin = Padding.Empty };
            var rows = new FluentLayout { Dock = DockStyle.Fill, ColumnCount = 1, RowCount = 2, BackColor = FluentTheme.Surface };
            rows.ColumnStyles.Add(new ColumnStyle(SizeType.Percent, 100));
            rows.RowStyles.Add(new RowStyle(SizeType.Percent, 100));
            rows.RowStyles.Add(new RowStyle(SizeType.Absolute, 42));

            _journalBox = new TextBox {
                Name = "JournalTextBox",
                Dock = DockStyle.Fill,
                Multiline = true,
                ReadOnly = true,
                ScrollBars = ScrollBars.Vertical,
                BorderStyle = BorderStyle.None,
                BackColor = FluentTheme.Surface,
                ForeColor = FluentTheme.Text,
                Font = new Font("Consolas", 9f),
                AccessibleName = "Журнал событий",
                Text = _preview ? "12:00:00 [INFO] core: Dagami AI Free v2.0.0-alpha.1 инициализирован без Node.js и WebView2." : ""
            };
            rows.Controls.Add(_journalBox, 0, 0);

            var btns = new FlowLayoutPanel { Dock = DockStyle.Fill, WrapContents = false, Padding = new Padding(0, 6, 0, 0), Margin = Padding.Empty };
            var refreshBtn = new FluentButton { Text = "Обновить", Height = 32 };
            refreshBtn.FitWidth(110);
            refreshBtn.Click += delegate { RefreshStateAsync(); };
            var copyBtn = new FluentButton { Text = "Копировать", Height = 32 };
            copyBtn.FitWidth(120);
            copyBtn.Click += delegate { if (!string.IsNullOrEmpty(_journalBox.Text)) Clipboard.SetText(_journalBox.Text); };
            var saveBtn = new FluentButton { Name = "SaveJournalButton", Text = "Сохранить диагностику", Height = 32 };
            saveBtn.FitWidth(185);
            saveBtn.Click += delegate { SaveTextToFile(_journalBox.Text, "DagamiAIFree-v2.log"); };
            btns.Controls.Add(refreshBtn);
            btns.Controls.Add(copyBtn);
            btns.Controls.Add(saveBtn);
            rows.Controls.Add(btns, 0, 1);

            card.Controls.Add(rows);
            return card;
        }

        private Panel BuildDiagnosticsPage() {
            var root = new FluentLayout { Dock = DockStyle.Fill, ColumnCount = 1, RowCount = 2, BackColor = BackColor };
            root.ColumnStyles.Add(new ColumnStyle(SizeType.Percent, 100));
            root.RowStyles.Add(new RowStyle(SizeType.Absolute, 110));
            root.RowStyles.Add(new RowStyle(SizeType.Percent, 100));

            var summaryCard = new FluentCard { Dock = DockStyle.Fill, Padding = new Padding(14, 10, 14, 10), Margin = new Padding(0, 0, 0, 8) };
            var sRows = new FluentLayout { Dock = DockStyle.Fill, ColumnCount = 1, RowCount = 3, BackColor = FluentTheme.Surface };
            sRows.ColumnStyles.Add(new ColumnStyle(SizeType.Percent, 100));
            sRows.RowStyles.Add(new RowStyle(SizeType.Absolute, 24));
            sRows.RowStyles.Add(new RowStyle(SizeType.Absolute, 24));
            sRows.RowStyles.Add(new RowStyle(SizeType.Absolute, 24));

            _diagApiLabel = FluentLabel("API-шлюз: проверка…", 9.5f, false);
            _diagBrowserLabel = FluentLabel("Системные браузеры: проверка…", 9.5f, false);
            _diagVaultLabel = FluentLabel("Хранилище секретов DPAPI: активно (0 Node.js, 0 Playwright)", 9.5f, false);
            sRows.Controls.Add(_diagApiLabel, 0, 0);
            sRows.Controls.Add(_diagBrowserLabel, 0, 1);
            sRows.Controls.Add(_diagVaultLabel, 0, 2);
            summaryCard.Controls.Add(sRows);
            root.Controls.Add(summaryCard, 0, 0);

            var jsonCard = new FluentCard { Dock = DockStyle.Fill, Padding = new Padding(12), Margin = Padding.Empty };
            var jRows = new FluentLayout { Dock = DockStyle.Fill, ColumnCount = 1, RowCount = 2, BackColor = FluentTheme.Surface };
            jRows.ColumnStyles.Add(new ColumnStyle(SizeType.Percent, 100));
            jRows.RowStyles.Add(new RowStyle(SizeType.Percent, 100));
            jRows.RowStyles.Add(new RowStyle(SizeType.Absolute, 42));

            _diagJsonBox = new TextBox {
                Name = "DiagnosticsJsonBox",
                Dock = DockStyle.Fill,
                Multiline = true,
                ReadOnly = true,
                ScrollBars = ScrollBars.Vertical,
                BorderStyle = BorderStyle.None,
                BackColor = FluentTheme.Surface,
                ForeColor = FluentTheme.Text,
                Font = new Font("Consolas", 9f),
                Text = _preview ? "{\n  \"zeroNodeJs\": true,\n  \"zeroPlaywright\": true,\n  \"configOk\": true\n}" : ""
            };
            jRows.Controls.Add(_diagJsonBox, 0, 0);

            var btns = new FlowLayoutPanel { Dock = DockStyle.Fill, WrapContents = false, Padding = new Padding(0, 6, 0, 0), Margin = Padding.Empty };
            var runDoctorBtn = new FluentButton { Text = "Обновить --doctor", Primary = true, Height = 32 };
            runDoctorBtn.FitWidth(165);
            runDoctorBtn.Click += delegate { LoadDoctorAsync(); };
            var openDirBtn = new FluentButton { Text = "Открыть папку данных", Height = 32 };
            openDirBtn.FitWidth(185);
            openDirBtn.Click += delegate { OpenDataDir(); };
            btns.Controls.Add(runDoctorBtn);
            btns.Controls.Add(openDirBtn);
            jRows.Controls.Add(btns, 0, 1);
            jsonCard.Controls.Add(jRows);
            root.Controls.Add(jsonCard, 0, 1);

            return root;
        }

        private Panel BuildRecoveryPage() {
            var card = new FluentCard { Dock = DockStyle.Fill, Padding = new Padding(14), Margin = Padding.Empty };
            var rows = new FluentLayout { Dock = DockStyle.Fill, ColumnCount = 1, RowCount = 3, BackColor = FluentTheme.Surface };
            rows.ColumnStyles.Add(new ColumnStyle(SizeType.Percent, 100));
            rows.RowStyles.Add(new RowStyle(SizeType.Absolute, 36));
            rows.RowStyles.Add(new RowStyle(SizeType.Absolute, 84));
            rows.RowStyles.Add(new RowStyle(SizeType.Percent, 100));

            var info = new Label {
                Dock = DockStyle.Fill,
                ForeColor = FluentTheme.Text,
                Text = "Инструменты восстановления работают без интернета и без API-ключа."
            };
            rows.Controls.Add(info, 0, 0);

            var btns = new FlowLayoutPanel { Dock = DockStyle.Fill, WrapContents = true, Margin = Padding.Empty };
            var resetCfgBtn = new FluentButton { Text = "Сбросить повреждённый конфиг", Height = 32 };
            resetCfgBtn.FitWidth(235);
            resetCfgBtn.Click += delegate { RunRecoveryAsync(true, true, false); };
            var clearProfBtn = new FluentButton { Text = "Очистить профили браузеров", Height = 32 };
            clearProfBtn.FitWidth(225);
            clearProfBtn.Click += delegate { RunRecoveryAsync(false, true, true); };
            var toggleAutoBtn = new FluentButton { Name = "ToggleAutostartButton", Text = "Отключить автозапуск", Height = 32 };
            toggleAutoBtn.FitWidth(190);
            toggleAutoBtn.Click += delegate { ToggleAutostart(); };
            var uninstallBtn = new FluentButton { Text = "Удалить приложение", Height = 32 };
            uninstallBtn.FitWidth(175);
            uninstallBtn.Click += delegate { ConfirmUninstall(); };
            btns.Controls.Add(resetCfgBtn);
            btns.Controls.Add(clearProfBtn);
            btns.Controls.Add(toggleAutoBtn);
            btns.Controls.Add(uninstallBtn);
            rows.Controls.Add(btns, 0, 1);

            _recoveryBox = new TextBox {
                Name = "RecoveryReportBox",
                Dock = DockStyle.Fill,
                Multiline = true,
                ReadOnly = true,
                ScrollBars = ScrollBars.Vertical,
                BorderStyle = BorderStyle.None,
                BackColor = FluentTheme.Surface,
                ForeColor = FluentTheme.Muted,
                Text = "Выберите действие при сбое конфигурации или зависании профиля браузера."
            };
            rows.Controls.Add(_recoveryBox, 0, 2);
            card.Controls.Add(rows);
            return card;
        }

        private ContextMenuStrip CreateThemeMenu() {
            var menu = new ContextMenuStrip();
            foreach (var entry in new[] { new[] { "system", "Системная" }, new[] { "light", "Светлая" }, new[] { "dark", "Тёмная" } }) {
                string mode = entry[0];
                var item = new ToolStripMenuItem(entry[1]) { Tag = mode };
                item.Click += delegate { ApplyThemeChoice(mode); };
                menu.Items.Add(item);
            }
            menu.Opening += delegate {
                foreach (ToolStripMenuItem opt in menu.Items) {
                    opt.Checked = (Convert.ToString(opt.Tag) == _themeMode);
                }
            };
            Disposed += delegate { menu.Close(); menu.Dispose(); };
            return menu;
        }

        public void ApplyThemeChoice(string mode) {
            if (!_preview) FluentTheme.SaveMode(mode);
            _themeMode = mode;
            bool prev = FluentTheme.SetMode(mode);
            FluentTheme.Apply(this, prev);
            _themeLink.Text = "Тема: " + (mode == "dark" ? "тёмная" : mode == "light" ? "светлая" : "системная");
        }

        protected override void WndProc(ref Message m) {
            base.WndProc(ref m);
            if (_themeMode == "system" && _themeLink != null && (m.Msg == 0x001a || m.Msg == 0x031a)) {
                bool prev = FluentTheme.SetMode("system");
                if (prev != FluentTheme.IsDark) FluentTheme.Apply(this, prev);
            }
        }

        public void ShowFluentPage(int index) {
            if (_pageControls == null || index < 0 || index >= _pageControls.Length) return;
            _currentPageIndex = index;
            for (int i = 0; i < _pageControls.Length; i++) {
                _pageControls[i].Visible = (i == index);
                if (i < _navigation.Count) {
                    _navigation[i].NavigationSelected = (i == index);
                    _navigation[i].Invalidate();
                }
            }
            _fluentHeading.Text = _pageNames[index];
            _fluentSubtitle.Text = _pageDescriptions[index];
            _pageControls[index].BringToFront();
            if (!_preview && index == 4) LoadDoctorAsync();
            if (!_preview && index == 3) RefreshStateAsync();
        }

        public void SelectPageById(string pageId) {
            switch ((pageId ?? "").ToLowerInvariant()) {
                case "chat": ShowFluentPage(1); break;
                case "api": ShowFluentPage(2); break;
                case "journal": ShowFluentPage(3); break;
                case "diagnostics": ShowFluentPage(4); break;
                case "recovery": ShowFluentPage(5); break;
                default: ShowFluentPage(0); break;
            }
        }

        public string HandleRemoteActivation(NativeLaunchRequest req) {
            if (WindowState == FormWindowState.Minimized) WindowState = FormWindowState.Normal;
            ShowInTaskbar = true;
            Show();
            Activate();
            if (req != null) {
                if (req.Recovery) ShowFluentPage(5);
                else if (!string.IsNullOrEmpty(req.TargetPage)) SelectPageById(req.TargetPage);
            }
            return "";
        }

        private void SetupTray() {
            var menu = new ContextMenuStrip();
            menu.Items.Add("Открыть окно", null, delegate { HandleRemoteActivation(null); });
            menu.Items.Add("Восстановление", null, delegate { HandleRemoteActivation(new NativeLaunchRequest { Recovery = true }); });
            menu.Items.Add(new ToolStripSeparator());
            menu.Items.Add("Выход", null, delegate {
                _allowClose = true;
                Close();
            });
            _tray = new NotifyIcon {
                Icon = Brand.LoadIcon(),
                Text = Brand.Name + " " + Brand.Version,
                ContextMenuStrip = menu,
                Visible = true
            };
            _tray.DoubleClick += delegate { HandleRemoteActivation(null); };
        }

        private void SetupTimer() {
            _refreshTimer = new System.Windows.Forms.Timer { Interval = 3000 };
            _refreshTimer.Tick += delegate {
                if (!IsBusy && Visible && WindowState != FormWindowState.Minimized) {
                    RefreshStateAsync();
                }
            };
            _refreshTimer.Start();
        }

        protected override void OnFormClosing(FormClosingEventArgs e) {
            if (!_preview && !_allowClose && e.CloseReason == CloseReason.UserClosing) {
                e.Cancel = true;
                Hide();
                if (_refreshTimer != null) _refreshTimer.Stop();
                return;
            }
            if (_refreshTimer != null) _refreshTimer.Stop();
            if (_tray != null) {
                _tray.Visible = false;
                _tray.Dispose();
            }
            if (_bridge != null) _bridge.Dispose();
            base.OnFormClosing(e);
        }

        private void FitProviderColumns() {
            if (_providerList == null || _providerList.Columns.Count < 3) return;
            int w = Math.Max(480, _providerList.ClientSize.Width - 20);
            _providerList.Columns[0].Width = 140;
            _providerList.Columns[1].Width = 150;
            _providerList.Columns[2].Width = Math.Max(160, w - 290);
        }

        private void SyncChatModels() {
            var prov = _chatProviderBox.SelectedItem as ProviderOption;
            _chatModelBox.Items.Clear();
            if (prov == null) return;
            for (int i = 0; i < prov.Models.Length; i++) _chatModelBox.Items.Add(prov.Models[i]);
            if (_chatModelBox.Items.Count > 0) _chatModelBox.SelectedIndex = 0;
        }

        private void LoadInitialState() {
            if (_preview) {
                _providerList.Items.Clear();
                for (int i = 0; i < PreviewCatalog.Length; i++) {
                    var p = PreviewCatalog[i];
                    string st = i == 0 ? "Сессия сохранена — генерация не проверена" : "Сессия не сохранена";
                    var item = new ListViewItem(new[] { p.Label, p.Id + ".web", st }) { Tag = p.Id };
                    _providerList.Items.Add(item);
                }
                if (_providerList.Items.Count > 0) _providerList.Items[0].Selected = true;
                FitProviderColumns();
                _diagApiLabel.Text = "API-шлюз: предпросмотр http://127.0.0.1:4317/v1";
                _diagBrowserLabel.Text = "Системные браузеры: Brave / Chrome / Edge (raw CDP)";
                return;
            }
            RefreshStateAsync();
        }

        private void RefreshStateAsync() {
            if (_bridge == null || !_bridge.IsRunning) return;
            ThreadPool.QueueUserWorkItem(delegate {
                try {
                    var snap = _bridge.GetSnapshot();
                    if (IsDisposed) return;
                    BeginInvoke(new Action(delegate { ApplySnapshot(snap); }));
                } catch { }
            });
        }

        private void ApplySnapshot(Dictionary<string, object> snap) {
            if (snap == null) return;
            _applyingSnapshot = true;
            try {
            var provs = snap.ContainsKey("providers") ? snap["providers"] as object[] : null;
            if (provs != null) {
                string selectedId = SelectedProviderId();
                _providerList.BeginUpdate();
                try {
                    _providerList.Items.Clear();
                    for (int i = 0; i < provs.Length; i++) {
                        var p = provs[i] as Dictionary<string, object>;
                        if (p == null) continue;
                        string id = Convert.ToString(p["id"]);
                        string label = Convert.ToString(p["label"]);
                        string host = Convert.ToString(p["host"]);
                        string st = Convert.ToString(p["statusLabel"]);
                        var item = new ListViewItem(new[] { label, host, st }) { Tag = id };
                        _providerList.Items.Add(item);
                        if (id == selectedId || (string.IsNullOrEmpty(selectedId) && i == 0)) {
                            item.Selected = true;
                        }
                    }
                } finally {
                    _providerList.EndUpdate();
                }
            }

            bool apiRunning = snap.ContainsKey("apiRunning") && Convert.ToBoolean(snap["apiRunning"]);
            string apiUrl = snap.ContainsKey("apiUrl") ? Convert.ToString(snap["apiUrl"]) : "http://127.0.0.1:4317/v1";
            _apiStatusLabel.Text = (apiRunning ? "API работает: " : "API остановлен: ") + apiUrl;
            _apiToggleBtn.Text = apiRunning ? "Остановить API" : "Запустить API";
            if (snap.ContainsKey("apiKey") && !_apiKeyBox.Focused) {
                _apiKeyBox.Text = Convert.ToString(snap["apiKey"]);
            }

            var settings = snap.ContainsKey("settings") ? snap["settings"] as Dictionary<string, object> : null;
            if (settings != null) {
                if (!_apiPortBox.Focused && settings.ContainsKey("apiPort")) _apiPortBox.Text = Convert.ToString(settings["apiPort"]);
                if (settings.ContainsKey("bindAllInterfaces")) _apiLanBox.Checked = Convert.ToBoolean(settings["bindAllInterfaces"]);
                if (settings.ContainsKey("browserPreference")) {
                    string pref = Convert.ToString(settings["browserPreference"]);
                    int idx = _browserPrefBox.FindStringExact(pref);
                    if (idx >= 0 && _browserPrefBox.SelectedIndex != idx) _browserPrefBox.SelectedIndex = idx;
                }
            }

            string defBr = snap.ContainsKey("defaultBrowser") ? Convert.ToString(snap["defaultBrowser"]) : "";
            var browsers = snap.ContainsKey("browsers") ? snap["browsers"] as object[] : null;
            int brCount = browsers == null ? 0 : browsers.Length;
            _diagApiLabel.Text = "API-шлюз: " + (apiRunning ? "активен (" + apiUrl + ")" : "остановлен");
            _diagBrowserLabel.Text = string.Format("Системные браузеры: {0} найдено (по умолчанию: {1})", brCount, string.IsNullOrEmpty(defBr) ? "не определён" : defBr);

            if (snap.ContainsKey("events")) {
                var evs = snap["events"] as object[];
                if (evs != null) {
                    var sb = new StringBuilder();
                    for (int i = 0; i < evs.Length; i++) {
                        var ev = evs[i] as Dictionary<string, object>;
                        if (ev == null) continue;
                        sb.AppendFormat("{0} [{1}] {2}: {3}\r\n", ev["time"], ev["level"], ev["scope"], ev["message"]);
                    }
                    string nextJournal = sb.ToString();
                    if (_journalBox.Text != nextJournal) _journalBox.Text = nextJournal;
                }
            }
            UpdateSelectedProviderActions();
            } finally {
                _applyingSnapshot = false;
            }
        }

        private string SelectedProviderId() {
            if (_providerList == null || _providerList.SelectedItems.Count == 0) return "";
            return Convert.ToString(_providerList.SelectedItems[0].Tag);
        }

        private void UpdateSelectedProviderActions() {
            string id = SelectedProviderId();
            bool has = !string.IsNullOrEmpty(id);
            _loginBtn.Enabled = has && !IsBusy;
            _verifyBtn.Enabled = has && !IsBusy;
            _logoutBtn.Enabled = has && !IsBusy;
            if (has) {
                var item = _providerList.SelectedItems[0];
                _selectedProviderLabel.Text = item.Text + " (" + item.SubItems[1].Text + ")";
                _providerDetailLabel.Text = "Статус: " + item.SubItems[2].Text;
            }
        }

        private void LoginSelectedProviderAsync() {
            string id = SelectedProviderId();
            if (_preview || IsBusy || string.IsNullOrEmpty(id) || _bridge == null) return;
            _busyCount++;
            UpdateSelectedProviderActions();
            _nativeStatus.Text = "Открывается окно системного браузера для входа в " + id + "…";
            Logger.Log("Login started: " + id);
            ThreadPool.QueueUserWorkItem(delegate {
                string msg;
                try {
                    _bridge.LoginProvider(id);
                    msg = id + ": сессия сохранена в DPAPI (генерация ещё не проверена).";
                    Logger.Log("Login saved session: " + id);
                } catch (Exception ex) {
                    msg = "Ошибка входа " + id + ": " + ex.Message;
                    Logger.Log("Login failed (" + id + "): " + ex.Message);
                }
                if (!IsDisposed) {
                    BeginInvoke(new Action(delegate {
                        if (_busyCount > 0) _busyCount--;
                        _nativeStatus.Text = msg;
                        RefreshStateAsync();
                    }));
                }
            });
        }

        private void VerifySelectedProviderAsync() {
            string id = SelectedProviderId();
            if (_preview || IsBusy || string.IsNullOrEmpty(id) || _bridge == null) return;
            _busyCount++;
            UpdateSelectedProviderActions();
            _nativeStatus.Text = "Проверка реального ответа модели для " + id + "…";
            Logger.Log("Verify started: " + id);
            ThreadPool.QueueUserWorkItem(delegate {
                string msg;
                try {
                    var res = _bridge.VerifyProvider(id);
                    string txt = res.ContainsKey("text") ? Convert.ToString(res["text"]) : "OK";
                    msg = id + ": генерация подтверждена (" + txt.Replace("\r", " ").Replace("\n", " ") + ")";
                    Logger.Log("Verify succeeded: " + id);
                } catch (Exception ex) {
                    msg = "Проверка " + id + " не пройдена: " + ex.Message;
                    Logger.Log("Verify failed (" + id + "): " + ex.Message);
                }
                if (!IsDisposed) {
                    BeginInvoke(new Action(delegate {
                        if (_busyCount > 0) _busyCount--;
                        _nativeStatus.Text = msg;
                        RefreshStateAsync();
                    }));
                }
            });
        }

        private void LogoutSelectedProviderAsync() {
            string id = SelectedProviderId();
            if (_preview || string.IsNullOrEmpty(id) || _bridge == null) return;
            ThreadPool.QueueUserWorkItem(delegate {
                try {
                    _bridge.LogoutProvider(id);
                    Logger.Log("Logout completed: " + id);
                } catch (Exception ex) {
                    Logger.Log("Logout failed (" + id + "): " + ex.Message);
                }
                if (!IsDisposed) BeginInvoke(new Action(RefreshStateAsync));
            });
        }

        private void SendChatAsync() {
            if (_preview || _bridge == null) return;
            var prov = _chatProviderBox.SelectedItem as ProviderOption;
            string model = Convert.ToString(_chatModelBox.SelectedItem);
            string prompt = _chatPromptBox.Text.Trim();
            if (prov == null || string.IsNullOrEmpty(prompt)) return;

            _chatSendBtn.Enabled = false;
            _chatStopBtn.Enabled = true;
            _chatTranscript.AppendText("\r\n> [" + model + "] " + prompt + "\r\n");
            bool thinking = _chatThinkingBox.Checked;
            bool search = _chatSearchBox.Checked;

            ThreadPool.QueueUserWorkItem(delegate {
                try {
                    _bridge.StreamChat(prov.Id, model, prompt, thinking, search, delegate(string delta) {
                        if (!IsDisposed) {
                            BeginInvoke(new Action(delegate { _chatTranscript.AppendText(delta); }));
                        }
                    });
                    if (!IsDisposed) {
                        BeginInvoke(new Action(delegate {
                            _chatTranscript.AppendText("\r\n");
                            _nativeStatus.Text = "Ответ получен от " + model;
                        }));
                    }
                } catch (Exception ex) {
                    Logger.Log("Chat failed (" + prov.Id + "/" + model + "): " + ex.Message);
                    if (!IsDisposed) {
                        BeginInvoke(new Action(delegate {
                            _chatTranscript.AppendText("\r\n[Ошибка] " + ex.Message + "\r\n");
                            _nativeStatus.Text = "Ошибка запроса: " + ex.Message;
                        }));
                    }
                } finally {
                    if (!IsDisposed) {
                        BeginInvoke(new Action(delegate {
                            _chatSendBtn.Enabled = true;
                            _chatStopBtn.Enabled = false;
                        }));
                    }
                }
            });
        }

        private void ToggleApiAsync() {
            if (_preview || _bridge == null) return;
            bool stop = _apiToggleBtn.Text.StartsWith("Остановить");
            ThreadPool.QueueUserWorkItem(delegate {
                try {
                    if (stop) _bridge.StopApi();
                    else _bridge.StartApi();
                } catch (Exception ex) {
                    Logger.Log("ToggleApi failed: " + ex.Message);
                    if (!IsDisposed) BeginInvoke(new Action(delegate { _nativeStatus.Text = ex.Message; }));
                }
                if (!IsDisposed) BeginInvoke(new Action(RefreshStateAsync));
            });
        }

        private void SaveBrowserPreferenceAsync() {
            if (_preview || _applyingSnapshot || _bridge == null) return;
            SaveApiSettingsAsync();
        }

        private void SaveApiSettingsAsync() {
            if (_preview || _bridge == null) return;
            int port;
            if (!int.TryParse(_apiPortBox.Text.Trim(), out port) || port < 1024 || port > 65535) {
                _nativeStatus.Text = "Укажите порт от 1024 до 65535.";
                return;
            }
            bool lan = _apiLanBox.Checked;
            string pref = Convert.ToString(_browserPrefBox.SelectedItem);
            if (string.IsNullOrEmpty(pref)) pref = "auto";
            ThreadPool.QueueUserWorkItem(delegate {
                try {
                    var snap = _bridge.GetSnapshot();
                    var settings = snap["settings"] as Dictionary<string, object>;
                    if (settings != null) {
                        settings["apiPort"] = port;
                        settings["bindAllInterfaces"] = lan;
                        settings["browserPreference"] = pref;
                        _bridge.SaveSettings(settings);
                    }
                    Logger.Log("Settings saved");
                    if (!IsDisposed) BeginInvoke(new Action(delegate { _nativeStatus.Text = "Настройки сохранены."; RefreshStateAsync(); }));
                } catch (Exception ex) {
                    Logger.Log("SaveSettings failed: " + ex.Message);
                    if (!IsDisposed) BeginInvoke(new Action(delegate { _nativeStatus.Text = "Ошибка сохранения: " + ex.Message; }));
                }
            });
        }

        private void RegenerateKeyAsync() {
            if (_preview || _bridge == null) return;
            ThreadPool.QueueUserWorkItem(delegate {
                try {
                    var res = _bridge.RegenerateKey();
                    string k = res.ContainsKey("apiKey") ? Convert.ToString(res["apiKey"]) : "";
                    Logger.Log("API key regenerated");
                    if (!IsDisposed) BeginInvoke(new Action(delegate {
                        _apiKeyBox.Text = k;
                        _nativeStatus.Text = "Новый API-ключ сохранён в DPAPI.";
                    }));
                } catch (Exception ex) {
                    Logger.Log("RegenerateKey failed: " + ex.Message);
                    if (!IsDisposed) BeginInvoke(new Action(delegate { _nativeStatus.Text = ex.Message; }));
                }
            });
        }

        private void LoadDoctorAsync() {
            if (_preview || _bridge == null) return;
            ThreadPool.QueueUserWorkItem(delegate {
                try {
                    string raw = _bridge.GetDoctorJson();
                    if (!IsDisposed) BeginInvoke(new Action(delegate { _diagJsonBox.Text = raw; }));
                } catch (Exception ex) {
                    if (!IsDisposed) BeginInvoke(new Action(delegate { _diagJsonBox.Text = ex.Message; }));
                }
            });
        }

        private void RunRecoveryAsync(bool resetSettings, bool cleanLocks, bool clearProfiles) {
            if (_preview) {
                _recoveryBox.Text = "Предпросмотр: восстановление отключено.";
                return;
            }
            if (_bridge != null && _bridge.IsRunning) {
                ThreadPool.QueueUserWorkItem(delegate {
                    try {
                        var rep = _bridge.RunRecovery(resetSettings, cleanLocks, clearProfiles);
                        var list = rep.ContainsKey("completed") ? rep["completed"] as object[] : null;
                        string text = list == null ? "Выполнено." : string.Join("\r\n", Array.ConvertAll(list, Convert.ToString));
                        if (!IsDisposed) BeginInvoke(new Action(delegate { _recoveryBox.Text = text; RefreshStateAsync(); }));
                    } catch (Exception ex) {
                        if (!IsDisposed) BeginInvoke(new Action(delegate { _recoveryBox.Text = ex.Message; }));
                    }
                });
            } else {
                _recoveryBox.Text = RecoveryTool.RunLocalRecovery(resetSettings, cleanLocks, clearProfiles);
            }
        }

        private void ToggleAutostart() {
            if (_preview) return;
            try {
                bool cur = NativeStartup.Current.IsEnabled();
                NativeStartup.Current.SetEnabled(!cur);
                _recoveryBox.Text = !cur ? "Автозапуск включён (LeastPrivilege)." : "Автозапуск отключён.";
            } catch (Exception ex) {
                _recoveryBox.Text = "Ошибка автозапуска: " + ex.Message;
            }
        }

        private void ConfirmUninstall() {
            if (_preview) return;
            var res = MessageBox.Show(
                "Отключить автозапуск, очистить настройки и удалить исполняемые файлы Dagami AI Free из этой папки?",
                Brand.Name,
                MessageBoxButtons.YesNo,
                MessageBoxIcon.Question);
            if (res == DialogResult.Yes) {
                RecoveryTool.RunForm(true);
            }
        }

        private void CheckUpdatesAsync() {
            if (_preview) return;
            _nativeStatus.Text = "Проверка обновлений на GitHub…";
            ThreadPool.QueueUserWorkItem(delegate {
                string msg;
                try {
                    var rel = NativeUpdates.CheckLatest(true);
                    msg = rel == null ? "Обновлений пока нет." : "Доступен релиз: " + rel.Tag;
                } catch (Exception ex) {
                    msg = "Не удалось проверить обновления: " + ex.Message;
                }
                if (!IsDisposed) BeginInvoke(new Action(delegate { _nativeStatus.Text = msg; }));
            });
        }

        private void OpenDataDir() {
            try {
                Directory.CreateDirectory(Brand.DataDir);
                Process.Start(new ProcessStartInfo("explorer.exe", "\"" + Brand.DataDir + "\"") { UseShellExecute = true });
            } catch { }
        }

        private void OpenUrl(string url) {
            try { Process.Start(new ProcessStartInfo(url) { UseShellExecute = true }); } catch { }
        }

        private void SaveTextToFile(string text, string defaultName) {
            using (var dlg = new SaveFileDialog { FileName = defaultName, Filter = "Text (*.txt;*.log)|*.txt;*.log|All files|*.*" }) {
                if (dlg.ShowDialog(this) == DialogResult.OK) {
                    Logger.SaveToFile(dlg.FileName, text);
                }
            }
        }
    }
}
