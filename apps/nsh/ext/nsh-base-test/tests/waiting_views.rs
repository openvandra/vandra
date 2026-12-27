//! Rows that nsh still had views to make for as their list left the page, or
//! stopped showing: back on it, every one of those views is made and has its
//! size. The app's sidebar is made once and kept while it is closed.

use nsh_core::prelude::*;
use nsh_core::{
    ApproxTextEngine, CellSlot, Core, MountItem, NodeId, Op, Prop, ROOT_ID, Style, StylePatch,
    StyleValue, Tag,
};
use std::collections::{HashMap, HashSet};

type Style1<'a> = (&'a str, StyleValue<'a>);

fn style(id: NodeId, props: &[Style1<'_>]) -> Op {
    let mut style = Box::<Style>::default();
    let mut patch = StylePatch::default();
    for &(k, v) in props {
        patch.set(&mut style, k, v).unwrap();
    }
    Op::SetStyle { id, style, patch }
}

fn insert(parent: NodeId, child: NodeId) -> Op {
    Op::Insert {
        parent,
        child,
        before: None,
    }
}

fn made(id: NodeId, tag: Tag, parent: NodeId, props: &[Style1<'_>]) -> [Op; 3] {
    [Op::Create { id, tag }, style(id, props), insert(parent, id)]
}

const PAGE: NodeId = 3;
const LIST: NodeId = 2;

/// What the platform holds: the views made, and their last frames.
#[derive(Default)]
struct Screen {
    made: HashSet<NodeId>,
    sizes: HashMap<NodeId, (f32, f32)>,
}

struct Page {
    core: Core<ApproxTextEngine>,
    screen: Screen,
    /// Each row's title and its menu's button.
    contents: Vec<NodeId>,
}

impl Page {
    fn apply(&mut self, ops: impl IntoIterator<Item = Op>) {
        for op in ops {
            self.core.apply(op).unwrap();
        }
    }

    fn commit(&mut self) {
        let Some(batch) = self.core.commit() else {
            return;
        };
        for item in &batch.items {
            match item {
                MountItem::Create { id, .. } => {
                    self.screen.made.insert(*id);
                }
                MountItem::Delete { id } => {
                    self.screen.made.remove(id);
                }
                MountItem::Frame { id, frame } => {
                    let size = (frame.size.width.0, frame.size.height.0);
                    self.screen.sizes.insert(*id, size);
                }
                _ => {}
            }
        }
    }

    /// Display frames until nothing waits.
    fn frames(&mut self) {
        for _ in 0..400 {
            self.core.begin_mount_turn();
            self.commit();
            if !self.core.has_paced_mounts() {
                return;
            }
        }
        panic!("views still wait");
    }

    fn unmade(&self) -> usize {
        let made = &self.screen.made;
        self.contents.iter().filter(|id| !made.contains(id)).count()
    }

    fn empty(&self) -> usize {
        let sizes = &self.screen.sizes;
        self.contents
            .iter()
            .filter(|id| {
                self.screen.made.contains(id)
                    && sizes.get(id).is_none_or(|s| s.0 <= 0.0 || s.1 <= 0.0)
            })
            .count()
    }
}

/// A page of a list whose rows were just bound: those in sight are made, the
/// views of the others wait for the next frames.
fn page() -> Page {
    let core = Core::new(ApproxTextEngine, Size::new(px(320.0), px(480.0)));
    let mut page = Page {
        core,
        screen: Screen::default(),
        contents: Vec::new(),
    };
    let fill = [
        ("width", StyleValue::Number(320.0)),
        ("height", StyleValue::Number(400.0)),
    ];
    page.apply(made(PAGE, Tag::View, ROOT_ID, &fill));
    page.apply(made(LIST, Tag::List, PAGE, &fill));
    page.apply([
        Op::SetProp {
            id: LIST,
            prop: Prop::EstimatedItemSize(px(32.0)),
        },
        Op::SetProp {
            id: LIST,
            prop: Prop::Count(200),
        },
    ]);
    page.commit();
    let mut binds = Vec::new();
    page.core.take_list_binds(&mut binds);
    page.core.take_paced_list_binds(usize::MAX, &mut binds);
    for (slot, index) in binds.iter().flat_map(|b| b.binds.iter().copied()) {
        let cell = 100 + slot * 100;
        page.apply([
            Op::Create {
                id: cell,
                tag: Tag::Cell,
            },
            Op::SetProp {
                id: cell,
                prop: Prop::Slot(CellSlot::Item(slot)),
            },
            insert(LIST, cell),
        ]);
        let (row, lines, button, title) = (cell + 1, cell + 2, cell + 10, cell + 11);
        let tall = StyleValue::Number(32.0);
        page.apply(made(row, Tag::View, cell, &[("height", tall)]));
        // The tree's lines, in a box of no width.
        page.apply(made(
            lines,
            Tag::View,
            row,
            &[("position", StyleValue::Str("absolute")), ("height", tall)],
        ));
        page.apply(made(button, Tag::View, row, &[("height", tall)]));
        page.apply(made(
            title,
            Tag::View,
            button,
            &[("height", StyleValue::Number(20.0))],
        ));
        let menu = cell + 12;
        page.apply(made(
            menu,
            Tag::View,
            row,
            &[("height", StyleValue::Number(8.0))],
        ));
        page.contents.extend([title, menu]);
        page.apply([Op::SetProp {
            id: cell,
            prop: Prop::CellIndex(index),
        }]);
    }
    page.core.begin_mount_turn();
    page.commit();
    page
}

#[test]
fn rows_left_alone_are_all_made() {
    let mut page = page();
    assert!(page.unmade() > 0, "views wait");
    page.frames();
    assert_eq!((page.unmade(), page.empty()), (0, 0));
}

#[test]
fn rows_taken_away_with_their_page_are_made_when_it_is_back() {
    let mut page = page();
    let waiting = page.unmade();
    assert!(waiting > 0, "views wait");
    page.apply([Op::Remove {
        parent: ROOT_ID,
        child: PAGE,
    }]);
    page.frames();
    page.apply([insert(ROOT_ID, PAGE)]);
    page.frames();
    assert_eq!((page.unmade(), page.empty()), (0, 0));
}

#[test]
fn rows_hidden_with_their_page_have_their_sizes_when_it_shows_again() {
    let mut page = page();
    let waiting = page.unmade();
    assert!(waiting > 0, "views wait");
    let shown = |display| {
        style(
            PAGE,
            &[
                ("width", StyleValue::Number(320.0)),
                ("height", StyleValue::Number(400.0)),
                ("display", StyleValue::Str(display)),
            ],
        )
    };
    page.apply([shown("none")]);
    page.frames();
    page.apply([shown("flex")]);
    page.frames();
    assert_eq!((page.unmade(), page.empty()), (0, 0));
}
