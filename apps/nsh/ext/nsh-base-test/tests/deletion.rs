//! Deleting in the composer's editor as iOS reports it: where the deletion is
//! about to go, the caret it leaves, and only then the text without it, which
//! the engine can take a turn later.

use std::time::Duration;

use nsh_base::rich_editor::{
    extensions::starter,
    model::Schema,
    state::{EditorState, EditorStateConfig},
    view::{EditorSession, NodeViews, rich_editor},
};
use nsh_core::{PayloadValue, Size, platform::Os, prelude::*};
use nsh_engine::EngineConfig;
use nsh_testing::Headless;
use serde_json::json;

#[derive(Clone, PartialEq, Props)]
struct EditorProps {
    session: Option<EditorSession>,
}

#[component]
fn Editor(props: EditorProps) -> impl IntoElement {
    let session = props.session.clone().expect("a session");
    let read = {
        let session = session.clone();
        move || {
            let state = session.state();
            let doc = state.doc();
            let text = doc.text_between(0, doc.content().size(), Some("|"), None);
            // The caret as it counts in the text: the paragraph opens at 0.
            (text, state.selection().from() - 1)
        }
    };
    let shown = signal(read());
    let (changed, moved) = (read.clone(), read);
    view()
        .child(
            view().test_id("editor").w(px(600.0)).h(px(400.0)).child(
                rich_editor()
                    .editor(session)
                    .size_full()
                    .on_change(move |_: &_| shown.set(changed()))
                    .on_selection_change(move |_: &_| shown.set(moved())),
            ),
        )
        .child(text(move || {
            format!("Text {:?} at {}", shown.get().0, shown.get().1)
        }))
}

/// An editor on iOS holding `line`, its caret after `caret` characters.
fn start(line: &'static str, caret: usize) -> Headless {
    let make = move || {
        let schema = Schema::new(starter::schema_spec()).unwrap();
        let content = json!({"type": "doc", "content": [
            {"type": "paragraph", "content": [{"type": "text", "text": line}]},
        ]});
        let doc = schema.node_from_json(&content).unwrap();
        let plugins = starter::plugins(&schema);
        let config = EditorStateConfig::new(schema).doc(doc).plugins(plugins);
        EditorSession::new(EditorState::create(config).unwrap(), NodeViews::new())
    };
    let mut config = EngineConfig {
        viewport: Size::new(px(800.0), px(900.0)),
        ..EngineConfig::new(nsh_testing::windowed_root_with::<Editor>(move || {
            EditorProps {
                session: Some(make()),
            }
        }))
    };
    config.environment.os = Os::Ios;
    config.environment.apple_keyboard = true;
    let mut app = Headless::start(config).expect("the engine starts");
    see(&mut app, line, 0);
    app.type_text("id:editor", "").unwrap();
    for _ in 0..caret {
        app.press_key("right").unwrap();
    }
    see(&mut app, line, caret);
    app
}

fn see(app: &mut Headless, line: &str, caret: usize) {
    app.wait_for(&format!("text:Text {line:?} at {caret}"))
        .unwrap();
}

/// The driver does not say which node the editor's input is, so the event goes
/// to every one; only the input listens. Then the engine takes its turn.
fn send(app: &mut Headless, kind: EventKind, payload: &EventPayload) {
    for id in 1..4096 {
        app.engine()
            .control()
            .dispatch_event(id, kind, payload.clone());
    }
    app.wait(Duration::from_millis(50)).unwrap();
}

fn number(value: usize) -> PayloadValue {
    PayloadValue::Number(value as f64)
}

/// The platform's caret at `at`.
fn caret(app: &mut Headless, at: usize) {
    let payload = EventPayload::Map(vec![("start", number(at)), ("end", number(at))]);
    send(app, EventKind::SelectionChange, &payload);
}

/// The platform deletes `start..end` of what it holds, which leaves `rest`.
fn delete(app: &mut Headless, start: usize, end: usize, rest: &str) {
    let payload = EventPayload::Map(vec![
        ("key", PayloadValue::Str("Backspace".to_owned())),
        ("start", number(start)),
        ("end", number(end)),
    ]);
    send(app, EventKind::KeyPress, &payload);
    caret(app, start);
    let payload = EventPayload::Text {
        text: rest.to_owned(),
        count: 0,
    };
    send(app, EventKind::ChangeText, &payload);
}

#[test]
fn deleting_again_and_again_leaves_nothing() {
    let line = "after";
    let mut app = start(line, line.len());
    for end in (2..=line.len()).rev() {
        delete(&mut app, end - 1, end, &line[..end - 1]);
        see(&mut app, &line[..end - 1], end - 1);
    }
    delete(&mut app, 0, 1, "");
    see(&mut app, "", 0);
}

#[test]
fn chinese_goes_a_character_at_a_time() {
    let mut app = start("你好呀", 3);
    delete(&mut app, 2, 3, "你好");
    see(&mut app, "你好", 2);
    delete(&mut app, 1, 2, "你");
    see(&mut app, "你", 1);
}

/// The input holds only what is before the caret; what is after it stays.
#[test]
fn in_the_middle_it_takes_what_is_before_the_caret() {
    let mut app = start("abcdef", 4);
    delete(&mut app, 3, 4, "abc");
    see(&mut app, "abcef", 3);
    delete(&mut app, 2, 3, "ab");
    see(&mut app, "abef", 2);
}

/// A caret that no deletion explains is still followed: the keyboard's
/// trackpad.
#[test]
fn a_caret_the_keyboard_moves_is_followed() {
    let mut app = start("hello", 5);
    caret(&mut app, 3);
    see(&mut app, "hello", 3);
}
