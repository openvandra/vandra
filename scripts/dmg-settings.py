# dmgbuild settings for bin/Vandra.dmg; package-macos.sh passes the app and
# the background with -D. The icons sit where the background draws for them.
app = defines["app"]
files = [app]
symlinks = {"Applications": "/Applications"}
background = defines["background"]
window_rect = ((200, 200), (660, 360))
icon_size = 128
text_size = 13
show_status_bar = show_tab_view = show_toolbar = show_pathbar = show_sidebar = False
icon_locations = {"Vandra.app": (165, 190), "Applications": (495, 190)}
format = "ULFO"
