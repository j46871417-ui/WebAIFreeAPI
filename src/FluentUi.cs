using System;
using System.Drawing;
using System.Drawing.Drawing2D;
using System.IO;
using System.Runtime.InteropServices;
using System.Windows.Forms;
using Microsoft.Win32;

namespace WebAIFreeNative {

    internal static class FluentTheme {
        private static readonly Color[] Light = {
            Color.FromArgb(245, 246, 248), // Background
            Color.White,                   // Surface
            Color.FromArgb(239, 240, 244), // Sidebar
            Color.FromArgb(30, 32, 38),    // Text
            Color.FromArgb(100, 106, 117), // Muted
            Color.FromArgb(228, 230, 235), // Border
            Color.FromArgb(30, 107, 235)   // Accent
        };
        private static readonly Color[] Dark = {
            Color.FromArgb(23, 25, 30),
            Color.FromArgb(33, 36, 43),
            Color.FromArgb(28, 31, 37),
            Color.FromArgb(235, 238, 246),
            Color.FromArgb(174, 185, 202),
            Color.FromArgb(59, 67, 81),
            Color.FromArgb(139, 182, 255)
        };

        private static Color[] Palette { get { return IsDark ? Dark : Light; } }
        internal static bool IsDark { get; private set; }
        internal static Color Background { get { return Palette[0]; } }
        internal static Color Surface { get { return Palette[1]; } }
        internal static Color Sidebar { get { return Palette[2]; } }
        internal static Color Text { get { return Palette[3]; } }
        internal static Color Muted { get { return Palette[4]; } }
        internal static Color Border { get { return Palette[5]; } }
        internal static Color Accent { get { return Palette[6]; } }
        internal static Color Primary { get { return Pick(0x1e6beb, 0x245cc4); } }

        internal static Color Pick(int light, int dark) {
            return Color.FromArgb(unchecked((int)0xff000000) | (IsDark ? dark : light));
        }

        private static string PreferencePath {
            get { return Path.Combine(Brand.DataDir, "appearance.txt"); }
        }

        internal static string ReadMode() {
            try {
                string value = File.ReadAllText(PreferencePath).Trim();
                return (value == "dark" || value == "light") ? value : "system";
            } catch {
                return "system";
            }
        }

        internal static void SaveMode(string mode) {
            try {
                Directory.CreateDirectory(Path.GetDirectoryName(PreferencePath));
                File.WriteAllText(PreferencePath, mode);
            } catch { }
        }

        internal static bool SetMode(string mode) {
            bool previous = IsDark;
            IsDark = mode == "dark" || (mode == "system" && SystemDark());
            return previous;
        }

        private static bool SystemDark() {
            if (SystemInformation.HighContrast) return false;
            try {
                object val = Registry.GetValue(@"HKEY_CURRENT_USER\Software\Microsoft\Windows\CurrentVersion\Themes\Personalize", "AppsUseLightTheme", 1);
                return val != null && Convert.ToInt32(val) == 0;
            } catch {
                return false;
            }
        }

        [DllImport("dwmapi.dll")]
        private static extern int DwmSetWindowAttribute(IntPtr window, int attribute, ref int value, int size);

        [DllImport("uxtheme.dll", CharSet = CharSet.Unicode)]
        internal static extern int SetWindowTheme(IntPtr window, string application, string classes);

        internal static void Apply(Control root, bool previousDark) {
            foreach (Control child in root.Controls) Apply(child, previousDark);
            root.BackColor = Translate(root.BackColor, previousDark, false);
            root.ForeColor = Translate(root.ForeColor, previousDark, true);
            var link = root as LinkLabel;
            if (link != null) {
                link.LinkColor = Translate(link.LinkColor, previousDark, true);
                link.ActiveLinkColor = Accent;
                link.VisitedLinkColor = Accent;
                link.DisabledLinkColor = Muted;
            }
            var menu = root.ContextMenuStrip;
            if (menu != null) ApplyMenu(menu);
            var combo = root as ComboBox;
            if (combo != null) {
                combo.DrawItem -= DrawComboItem;
                combo.DrawMode = IsDark ? DrawMode.OwnerDrawFixed : DrawMode.Normal;
                if (IsDark) combo.DrawItem += DrawComboItem;
            }
            var scroll = root as ScrollableControl;
            if (combo != null || root is ListView || root is TextBoxBase || (scroll != null && scroll.AutoScroll)) {
                root.HandleCreated -= ThemeControlHandle;
                root.HandleCreated += ThemeControlHandle;
                if (root.IsHandleCreated) ThemeControlHandle(root, EventArgs.Empty);
            }
            if (root is Form) ApplyWindowCaption(root);
            root.Invalidate();
        }

        internal static void ApplyWindowCaption(Control control) {
            if (!control.IsHandleCreated) return;
            int enabled = IsDark ? 1 : 0;
            try { DwmSetWindowAttribute(control.Handle, 20, ref enabled, 4); } catch { }
        }

        private static void ThemeControlHandle(object sender, EventArgs e) {
            var control = (Control)sender;
            try {
                SetWindowTheme(control.Handle, IsDark ? (control is ComboBox ? "DarkMode_CFD" : "DarkMode_Explorer") : null, null);
                var list = control as FluentAppList;
                if (list != null) list.UpdateHeaderTheme();
            } catch { }
        }

        private static void DrawComboItem(object sender, DrawItemEventArgs e) {
            var box = (ComboBox)sender;
            bool selected = (e.State & DrawItemState.Selected) != 0 && (e.State & DrawItemState.ComboBoxEdit) == 0;
            using (var brush = new SolidBrush(selected ? Pick(0xe1ebfc, 0x32476c) : Surface)) {
                e.Graphics.FillRectangle(brush, e.Bounds);
            }
            if (e.Index >= 0 && e.Index < box.Items.Count) {
                TextRenderer.DrawText(e.Graphics, box.GetItemText(box.Items[e.Index]), box.Font, e.Bounds,
                    box.Enabled ? Text : Muted,
                    TextFormatFlags.VerticalCenter | TextFormatFlags.EndEllipsis | TextFormatFlags.NoPrefix);
            }
            e.DrawFocusRectangle();
        }

        internal static void ApplyMenu(ToolStrip menu) {
            menu.Renderer = IsDark ? new ToolStripProfessionalRenderer(new DarkMenuColors()) : new ToolStripProfessionalRenderer();
            menu.BackColor = Surface;
            menu.ForeColor = Text;
            foreach (ToolStripItem item in menu.Items) {
                item.ForeColor = Text;
                var nested = item as ToolStripDropDownItem;
                if (nested != null && nested.HasDropDownItems) ApplyMenu(nested.DropDown);
            }
        }

        private sealed class DarkMenuColors : ProfessionalColorTable {
            public override Color ToolStripDropDownBackground { get { return Surface; } }
            public override Color ImageMarginGradientBegin { get { return Surface; } }
            public override Color ImageMarginGradientMiddle { get { return Surface; } }
            public override Color ImageMarginGradientEnd { get { return Surface; } }
            public override Color MenuItemSelected { get { return Pick(0xe1ebfc, 0x32476c); } }
            public override Color MenuBorder { get { return Border; } }
            public override Color MenuItemBorder { get { return Border; } }
        }

        private static Color Translate(Color value, bool fromDark, bool foreground) {
            Color[] previous = fromDark ? Dark : Light;
            for (int i = foreground ? 3 : 0; i < (foreground ? previous.Length : 3); i++) {
                if (previous[i].ToArgb() == value.ToArgb()) return Palette[i];
            }
            if (foreground) {
                if ((value.IsSystemColor && value != SystemColors.HighlightText) || value == Color.Black) return Text;
                if (value == Color.Gray || value == Color.DimGray) return Muted;
            } else if (value.IsSystemColor) {
                return value == SystemColors.Window ? Surface : Background;
            }
            return value;
        }

        internal static GraphicsPath Rounded(Rectangle bounds, int radius) {
            int diameter = radius * 2;
            var path = new GraphicsPath();
            path.AddArc(bounds.Left, bounds.Top, diameter, diameter, 180, 90);
            path.AddArc(bounds.Right - diameter, bounds.Top, diameter, diameter, 270, 90);
            path.AddArc(bounds.Right - diameter, bounds.Bottom - diameter, diameter, diameter, 0, 90);
            path.AddArc(bounds.Left, bounds.Bottom - diameter, diameter, diameter, 90, 90);
            path.CloseFigure();
            return path;
        }
    }

    internal class FluentLayout : TableLayoutPanel {
        public FluentLayout() {
            DoubleBuffered = true;
            SetStyle(ControlStyles.ResizeRedraw | ControlStyles.AllPaintingInWmPaint, true);
        }
    }

    internal class FluentPageHost : Panel {
        public FluentPageHost() {
            DoubleBuffered = true;
            SetStyle(ControlStyles.ResizeRedraw | ControlStyles.AllPaintingInWmPaint, true);
        }
    }

    internal class FluentAppList : ListView {
        private const int LvmGetHeader = 0x101f;
        [DllImport("user32.dll")]
        private static extern IntPtr SendMessage(IntPtr window, int message, IntPtr wParam, IntPtr lParam);
        private readonly HeaderWindow _header;

        public FluentAppList() {
            DoubleBuffered = true;
            OwnerDraw = true;
            _header = new HeaderWindow(this);
        }

        protected override void OnHandleCreated(EventArgs e) {
            base.OnHandleCreated(e);
            UpdateHeaderTheme();
        }

        protected override void OnHandleDestroyed(EventArgs e) {
            if (_header.Handle != IntPtr.Zero) _header.ReleaseHandle();
            base.OnHandleDestroyed(e);
        }

        internal void UpdateHeaderTheme() {
            if (!IsHandleCreated) return;
            IntPtr header = SendMessage(Handle, LvmGetHeader, IntPtr.Zero, IntPtr.Zero);
            if (_header.Handle != header) {
                if (_header.Handle != IntPtr.Zero) _header.ReleaseHandle();
                if (header != IntPtr.Zero) _header.AssignHandle(header);
            }
            if (header != IntPtr.Zero) {
                try { FluentTheme.SetWindowTheme(header, FluentTheme.IsDark ? "DarkMode_ItemsView" : null, null); } catch { }
                Invalidate(true);
            }
        }

        protected override void OnDrawColumnHeader(DrawListViewColumnHeaderEventArgs e) {
            Color bg = FluentTheme.Pick(0xf7f8fa, 0x262a33);
            using (var brush = new SolidBrush(bg)) {
                e.Graphics.FillRectangle(brush, e.Bounds);
            }
            using (var pen = new Pen(FluentTheme.Border)) {
                e.Graphics.DrawLine(pen, e.Bounds.Left, e.Bounds.Bottom - 1, e.Bounds.Right, e.Bounds.Bottom - 1);
                e.Graphics.DrawLine(pen, e.Bounds.Right - 1, e.Bounds.Top + 4, e.Bounds.Right - 1, e.Bounds.Bottom - 4);
            }
            var textRect = new Rectangle(e.Bounds.Left + 8, e.Bounds.Top, Math.Max(0, e.Bounds.Width - 12), e.Bounds.Height);
            using (var hdrFont = new Font(Font, FontStyle.Bold)) {
                TextRenderer.DrawText(e.Graphics, e.Header.Text, hdrFont, textRect,
                    FluentTheme.Muted, TextFormatFlags.Left | TextFormatFlags.VerticalCenter | TextFormatFlags.EndEllipsis | TextFormatFlags.NoPrefix);
            }
        }

        protected override void OnDrawItem(DrawListViewItemEventArgs e) {
            if (View != View.Details) {
                e.DrawDefault = true;
                return;
            }
            Color bg = e.Item.Selected ? FluentTheme.Pick(0xe1ebfc, 0x2b4063) : FluentTheme.Surface;
            using (var brush = new SolidBrush(bg)) {
                e.Graphics.FillRectangle(brush, e.Bounds);
            }
        }

        protected override void OnDrawSubItem(DrawListViewSubItemEventArgs e) {
            Color bg = e.Item.Selected ? FluentTheme.Pick(0xe1ebfc, 0x2b4063) : FluentTheme.Surface;
            using (var brush = new SolidBrush(bg)) {
                e.Graphics.FillRectangle(brush, e.Bounds);
            }
            var textRect = new Rectangle(e.Bounds.Left + 8, e.Bounds.Top, Math.Max(0, e.Bounds.Width - 12), e.Bounds.Height);
            TextRenderer.DrawText(e.Graphics, e.SubItem.Text, Font, textRect,
                FluentTheme.Text, TextFormatFlags.Left | TextFormatFlags.VerticalCenter | TextFormatFlags.EndEllipsis | TextFormatFlags.NoPrefix);
        }

        protected override void OnSizeChanged(EventArgs e) {
            base.OnSizeChanged(e);
            Invalidate();
        }

        private sealed class HeaderWindow : NativeWindow {
            private readonly FluentAppList _list;
            public HeaderWindow(FluentAppList list) { _list = list; }
            protected override void WndProc(ref Message message) {
                base.WndProc(ref message);
                if (message.Msg != 0x000f || Handle == IntPtr.Zero) return;
                int end = 0;
                foreach (ColumnHeader column in _list.Columns) end += column.Width;
                Color bg = FluentTheme.Pick(0xf7f8fa, 0x262a33);
                using (var graphics = Graphics.FromHwnd(Handle))
                using (var brush = new SolidBrush(bg))
                using (var pen = new Pen(FluentTheme.Border)) {
                    RectangleF bounds = graphics.VisibleClipBounds;
                    if (end < bounds.Right) {
                        graphics.FillRectangle(brush, end, bounds.Top, bounds.Right - end, bounds.Height);
                        graphics.DrawLine(pen, end, bounds.Bottom - 1, bounds.Right, bounds.Bottom - 1);
                    }
                }
            }
        }
    }

    internal class FluentCard : Panel {
        public FluentCard() {
            SetStyle(ControlStyles.UserPaint | ControlStyles.AllPaintingInWmPaint | ControlStyles.OptimizedDoubleBuffer | ControlStyles.ResizeRedraw, true);
            Padding = new Padding(18);
            BackColor = FluentTheme.Surface;
            Margin = new Padding(0, 0, 0, 12);
        }

        protected override void OnPaintBackground(PaintEventArgs e) {
            using (var background = new SolidBrush(Parent == null ? FluentTheme.Background : Parent.BackColor)) {
                e.Graphics.FillRectangle(background, e.ClipRectangle);
            }
            e.Graphics.SmoothingMode = SmoothingMode.AntiAlias;
            if (Width < 24 || Height < 24) return;
            using (var path = FluentTheme.Rounded(new Rectangle(0, 0, Width - 1, Height - 1), 16))
            using (var brush = new SolidBrush(BackColor))
            using (var pen = new Pen(FluentTheme.Border)) {
                e.Graphics.FillPath(brush, path);
                e.Graphics.DrawPath(pen, path);
            }
        }
    }

    internal class FluentButton : Button {
        public bool Primary { get; set; }
        public int NavigationGlyph;
        public bool NavigationSelected { get; set; }
        private bool _hover;
        private bool _pressed;

        public FluentButton() {
            NavigationGlyph = -1;
            FlatStyle = FlatStyle.Flat;
            FlatAppearance.BorderSize = 0;
            UseVisualStyleBackColor = false;
            BackColor = FluentTheme.Surface;
            ForeColor = FluentTheme.Text;
            MinimumSize = new Size(0, 32);
            Padding = new Padding(12, 2, 12, 2);
            Margin = new Padding(0, 0, 8, 4);
            SetStyle(ControlStyles.UserPaint | ControlStyles.AllPaintingInWmPaint | ControlStyles.OptimizedDoubleBuffer | ControlStyles.ResizeRedraw, true);
        }

        public void FitWidth(int minWidth) {
            Size measured = TextRenderer.MeasureText(Text ?? "", Font);
            int extra = NavigationGlyph >= 0 ? 58 : 30;
            Width = Math.Max(minWidth, measured.Width + extra);
        }

        protected override void OnMouseEnter(EventArgs e) { _hover = true; Invalidate(); base.OnMouseEnter(e); }
        protected override void OnMouseLeave(EventArgs e) { _hover = false; _pressed = false; Invalidate(); base.OnMouseLeave(e); }
        protected override void OnMouseDown(MouseEventArgs e) { _pressed = true; Invalidate(); base.OnMouseDown(e); }
        protected override void OnMouseUp(MouseEventArgs e) { _pressed = false; Invalidate(); base.OnMouseUp(e); }
        protected override void OnGotFocus(EventArgs e) { Invalidate(); base.OnGotFocus(e); }
        protected override void OnLostFocus(EventArgs e) { Invalidate(); base.OnLostFocus(e); }

        protected override void OnPaint(PaintEventArgs e) {
            Control surface = Parent;
            while (surface != null && surface.BackColor == Color.Transparent) surface = surface.Parent;
            var hero = surface as FluentHero;
            if (hero != null) {
                Point origin = hero.PointToClient(PointToScreen(Point.Empty));
                using (var gradient = hero.Gradient(new Point(-origin.X, -origin.Y))) {
                    e.Graphics.FillRectangle(gradient, e.ClipRectangle);
                }
            } else {
                Color color = (Parent == null || Parent.BackColor == Color.Transparent) ? FluentTheme.Background : Parent.BackColor;
                using (var background = new SolidBrush(color)) {
                    e.Graphics.FillRectangle(background, e.ClipRectangle);
                }
            }
            e.Graphics.SmoothingMode = SmoothingMode.AntiAlias;
            Color fill = Primary ? FluentTheme.Primary : NavigationSelected ? FluentTheme.Pick(0xe1ebfc, 0x2b4063) : BackColor;
            if (_hover && Enabled) fill = Primary ? FluentTheme.Pick(0x185bd5, 0x2a67d0) : FluentTheme.Pick(0xebf0f7, 0x303949);
            if (_pressed && Enabled) fill = Primary ? FluentTheme.Pick(0x144cb4, 0x2151a6) : FluentTheme.Pick(0xdbe5f2, 0x3c4d67);
            if (!Enabled) fill = FluentTheme.Pick(0xeef0f3, 0x292d37);
            if (hero != null && Enabled) {
                fill = Color.FromArgb(unchecked((int)0xff000000) |
                    (Primary ? (_pressed ? 0xd3e0fc : _hover ? 0xe1eaff : 0xf0f4ff) :
                               (_pressed ? 0x172443 : _hover ? 0x2e4479 : 0x263760)));
            }
            Color text = !Enabled ? FluentTheme.Muted : hero != null ? (Primary ? Color.FromArgb(29, 46, 86) : Color.White) : Primary ? Color.White : ForeColor;
            using (var path = FluentTheme.Rounded(new Rectangle(0, 0, Width - 1, Height - 1), 9))
            using (var brush = new SolidBrush(fill))
            using (var pen = new Pen(Primary || NavigationSelected || NavigationGlyph >= 0 ? fill : FluentTheme.Border)) {
                e.Graphics.FillPath(brush, path);
                e.Graphics.DrawPath(pen, path);
            }
            if (NavigationGlyph >= 0) NavGlyph.Draw(e.Graphics, NavigationGlyph, new Rectangle(10, (Height - 24) / 2, 24, 24));
            TextRenderer.DrawText(e.Graphics, Text, Font,
                new Rectangle(NavigationGlyph >= 0 ? 42 : 10, 0, Width - (NavigationGlyph >= 0 ? 46 : 20), Height),
                text,
                (NavigationGlyph >= 0 ? TextFormatFlags.Left : TextFormatFlags.HorizontalCenter) | TextFormatFlags.VerticalCenter | TextFormatFlags.EndEllipsis);
            if (Focused && ShowFocusCues) {
                ControlPaint.DrawFocusRectangle(e.Graphics, new Rectangle(4, 4, Width - 8, Height - 8), text, fill);
            }
        }
    }

    internal static class NavGlyph {
        internal static void Draw(Graphics g, int kind, Rectangle box) {
            Color color = kind == 0 ? FluentTheme.Primary
                : kind == 1 ? Color.FromArgb(37, 134, 92)
                : kind == 2 ? Color.FromArgb(24, 141, 146)
                : kind == 3 ? Color.FromArgb(191, 118, 32)
                : kind == 4 ? Color.FromArgb(95, 112, 168)
                : Color.FromArgb(112, 119, 132);
            using (var path = FluentTheme.Rounded(box, 7))
            using (var brush = new SolidBrush(color)) {
                g.FillPath(brush, path);
            }
            var saved = g.Save();
            g.TranslateTransform(box.Left, box.Top);
            g.ScaleTransform(box.Width / 25f, box.Height / 25f);
            using (var pen = new Pen(Color.White, 1.6f)) {
                pen.StartCap = LineCap.Round;
                pen.EndCap = LineCap.Round;
                if (kind == 0) {
                    g.DrawLines(pen, new[] { new Point(6, 12), new Point(12, 6), new Point(19, 12) });
                    g.DrawLines(pen, new[] { new Point(8, 11), new Point(8, 19), new Point(17, 19), new Point(17, 11) });
                } else if (kind == 1) {
                    g.DrawRectangle(pen, 6, 7, 13, 10);
                    g.DrawLine(pen, 9, 11, 16, 11);
                    g.DrawLine(pen, 9, 14, 14, 14);
                } else if (kind == 2) {
                    g.DrawEllipse(pen, 6, 6, 13, 13);
                    g.DrawEllipse(pen, 10, 6, 5, 13);
                    g.DrawLine(pen, 6, 12, 19, 12);
                } else if (kind == 3) {
                    g.DrawRectangle(pen, 7, 6, 11, 14);
                    g.DrawLine(pen, 10, 10, 15, 10);
                    g.DrawLine(pen, 10, 13, 15, 13);
                    g.DrawLine(pen, 10, 16, 13, 16);
                } else {
                    for (int y = 7; y <= 19; y += 6) g.DrawLine(pen, 6, y, 19, y);
                    g.DrawEllipse(pen, 9, 5, 4, 4);
                    g.DrawEllipse(pen, 14, 11, 4, 4);
                    g.DrawEllipse(pen, 8, 17, 4, 4);
                }
            }
            g.Restore(saved);
        }
    }

    internal class FluentHero : Panel {
        public FluentHero() {
            DoubleBuffered = true;
            BackColor = Color.FromArgb(36, 102, 231);
            SetStyle(ControlStyles.ResizeRedraw, true);
        }

        internal LinearGradientBrush Gradient(Point origin) {
            return new LinearGradientBrush(
                new Rectangle(origin, new Size(Math.Max(1, Width - 1), Math.Max(1, Height - 1))),
                FluentTheme.Pick(0x1e6ef2, 0x234b96),
                FluentTheme.Pick(0x4350d2, 0x363778),
                20f);
        }

        protected override void OnPaintBackground(PaintEventArgs e) {
            using (var brush = new SolidBrush(Parent == null ? FluentTheme.Background : Parent.BackColor)) {
                e.Graphics.FillRectangle(brush, ClientRectangle);
            }
            if (Width < 44 || Height < 44) return;
            e.Graphics.SmoothingMode = SmoothingMode.AntiAlias;
            using (var path = FluentTheme.Rounded(new Rectangle(0, 0, Width - 1, Height - 1), 18))
            using (var brush = Gradient(Point.Empty)) {
                e.Graphics.FillPath(brush, path);
            }
        }
    }
}
