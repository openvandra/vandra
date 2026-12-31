//! Inserting multiple consecutive newlines in the composer's rich editor:
//! every Shift+Enter inserts a hardBreak, grows the editor by a full line,
//! and keeps a trailing zero-width filler so CoreText places the caret on the
//! newly created empty line; line-end commands on empty lines between breaks
//! stay on that line instead of snapping to or deleting the previous line.

use nsh_base::rich_editor::{
    commands::{BoxCommand, base_keymap},
    extensions::{keymap::keymap, kit, starter},
    model::Schema,
    state::{EditorState, EditorStateConfig},
    view::{EditorSession, NodeViews, RichEditorEvent, rich_editor},
};
use nsh_core::{Size, platform::Os, prelude::*};
use nsh_engine::EngineConfig;
use nsh_testing::Headless;
use serde_json::json;

#[derive(Clone, PartialEq, Props)]
struct ComposerEditorProps {
    session: Option<EditorSession>,
}

#[component]
fn ComposerEditor(props: ComposerEditorProps) -> impl IntoElement {
    let session = props.session.clone().expect("a session");
    let read = {
        let session = session.clone();
        move || {
            let state = session.state();
            let doc = state.doc();
            let mut text = String::new();
            for b in 0..doc.child_count() {
                if b > 0 {
                    text.push('\n');
                }
                let block = doc.child(b);
                for i in 0..block.child_count() {
                    let node = block.child(i);
                    if let Some(t) = node.text() {
                        text.push_str(t);
                    } else if node.ty().name() == "hardBreak" {
                        text.push('\n');
                    }
                }
            }
            (text, state.selection().from() - 1)
        }
    };
    let shown = signal(read());
    let content_height = signal(0.0_f32);
    let (changed, moved) = (read.clone(), read);
    view()
        .child(
            view().test_id("editor").w(px(600.0)).h(px(400.0)).child(
                rich_editor()
                    .editor(session)
                    .size_full()
                    .on_change(move |_: &_| shown.set(changed()))
                    .on_selection_change(move |_: &_| shown.set(moved()))
                    .on_content_size_change(move |e: &RichEditorEvent| {
                        if let RichEditorEvent::ContentSizeChange { content_size } = e {
                            content_height.set(content_size.height.0);
                        }
                    }),
            ),
        )
        .child(text(move || {
            let (value, caret) = shown.get();
            format!("Text {value:?} at {caret}")
        }))
        .child(text(move || {
            format!("Height {}", content_height.get().round() as i32)
        }))
}

fn start(initial: &'static str) -> Headless {
    let make = move || {
        let schema = Schema::new(starter::schema_spec()).unwrap();
        let content = if initial.is_empty() {
            json!({"type": "doc", "content": [{"type": "paragraph"}]})
        } else {
            json!({"type": "doc", "content": [
                {"type": "paragraph", "content": [{"type": "text", "text": initial}]},
            ]})
        };
        let doc = schema.node_from_json(&content).unwrap();
        // Match agentui-nsh's Composer: Shift+Enter and Enter insert hardBreak.
        let line_break: Vec<(String, BoxCommand)> = kit::hard_break_keys(&schema, false)
            .into_iter()
            .filter(|(k, _)| k == "Shift-Enter")
            .flat_map(|(k, c)| [(k, c.clone()), ("Enter".into(), c)])
            .collect();
        let plugins = vec![keymap(line_break), keymap(base_keymap())];
        let config = EditorStateConfig::new(schema).doc(doc).plugins(plugins);
        EditorSession::new(EditorState::create(config).unwrap(), NodeViews::new())
    };
    let mut config = EngineConfig {
        viewport: Size::new(px(800.0), px(900.0)),
        ..EngineConfig::new(nsh_testing::windowed_root_with::<ComposerEditor>(
            move || ComposerEditorProps {
                session: Some(make()),
            },
        ))
    };
    config.environment.os = Os::MacOs;
    config.environment.apple_keyboard = true;
    let mut app = Headless::start(config).expect("the engine starts");
    see(&mut app, initial, 0);
    app.type_text("id:editor", "").unwrap();
    for _ in 0..initial.chars().count() {
        app.press_key("right").unwrap();
    }
    see(&mut app, initial, initial.chars().count());
    app
}

fn see(app: &mut Headless, value: &str, caret: usize) {
    app.wait_for(&format!("text:Text {value:?} at {caret}"))
        .unwrap();
}

fn rendered_height(app: &Headless) -> i32 {
    app.screen()
        .texts()
        .iter()
        .find_map(|t| t.strip_prefix("Height ")?.parse::<i32>().ok())
        .expect("Height label")
}

#[test]
fn multiple_consecutive_shift_enters_at_end_grow_each_time_and_keep_trailing_filler() {
    let mut app = start("hello");
    app.settle();
    let one_line = rendered_height(&app);
    assert!(one_line > 0, "expected positive baseline height");

    let mut prev_height = one_line;
    for count in 1..=4 {
        app.press_key("shift+enter").unwrap();
        let expected = format!("hello{}", "\n".repeat(count));
        see(&mut app, &expected, 5 + count);
        app.settle();
        let height = rendered_height(&app);
        assert!(
            height > prev_height,
            "shift+enter #{count} did not grow editor height: prev={prev_height}, now={height}"
        );
        assert!(
            app.screen().texts().iter().any(|t| t.ends_with('\u{200B}')),
            "shift+enter #{count} missing trailing zero-width filler"
        );
        prev_height = height;
    }

    // Typing after multiple newlines lands at the end and drops the trailing filler.
    app.type_text("id:editor", "world").unwrap();
    see(&mut app, "hello\n\n\n\nworld", 14);
    app.settle();
    assert!(
        !app.screen()
            .texts()
            .iter()
            .any(|t| t.contains("hello") && t.ends_with('\u{200B}')),
        "non-trailing break should not keep trailing filler"
    );

    // Backspacing removes text and every newline cleanly back to the first line.
    for _ in 0..5 {
        app.press_key("backspace").unwrap();
    }
    see(&mut app, "hello\n\n\n\n", 9);
    for remaining in (0..4).rev() {
        app.press_key("backspace").unwrap();
        let expected = format!("hello{}", "\n".repeat(remaining));
        see(&mut app, &expected, 5 + remaining);
    }
    app.settle();
    assert_eq!(rendered_height(&app), one_line);
}

#[test]
fn multiple_newlines_in_an_empty_editor_work_before_and_after_typing() {
    let mut app = start("");
    app.settle();
    let one_line = rendered_height(&app);
    let mut prev_height = one_line;

    for count in 1..=3 {
        app.press_key("shift+enter").unwrap();
        let expected = "\n".repeat(count);
        see(&mut app, &expected, count);
        app.settle();
        let height = rendered_height(&app);
        assert!(
            height > prev_height,
            "empty shift+enter #{count} did not grow height: prev={prev_height}, now={height}"
        );
        prev_height = height;
    }

    app.type_text("id:editor", "after").unwrap();
    see(&mut app, "\n\n\nafter", 8);
}

#[test]
fn multiple_newlines_in_the_middle_can_be_inserted_edited_and_deleted() {
    let mut app = start("xyb");
    app.settle();
    let one_line = rendered_height(&app);

    // Place caret between "xy" and "b", then insert three consecutive newlines.
    app.press_key("left").unwrap();
    see(&mut app, "xyb", 2);
    let mut prev_height = one_line;
    for count in 1..=3 {
        app.press_key("shift+enter").unwrap();
        let expected = format!("xy{}b", "\n".repeat(count));
        see(&mut app, &expected, 2 + count);
        app.settle();
        let height = rendered_height(&app);
        assert!(
            height > prev_height,
            "middle shift+enter #{count} did not grow height: prev={prev_height}, now={height}"
        );
        prev_height = height;
    }

    // Step left onto the second blank line, type text there, then backspace it and the breaks.
    app.press_key("left").unwrap();
    see(&mut app, "xy\n\n\nb", 4);
    app.type_text("id:editor", "mid").unwrap();
    see(&mut app, "xy\n\nmid\nb", 7);

    for _ in 0..3 {
        app.press_key("backspace").unwrap();
    }
    see(&mut app, "xy\n\n\nb", 4);
    app.press_key("backspace").unwrap();
    see(&mut app, "xy\n\nb", 3);
    app.press_key("backspace").unwrap();
    see(&mut app, "xy\nb", 2);
}
