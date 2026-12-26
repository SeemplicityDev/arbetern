Every page is a side menu, a page and, where there is something to show beside it, a pane.

- The menu is `menu-width` wide on the `frame` colour and stays in view while the page scrolls. It holds every page, Ask or find, and the profile menu with the theme.
- The page is the `page` colour and never gets narrower than 560 px. The pane is the `pane` colour and 328 to 460 px wide.
- In a window narrower than 1,120 px the pane moves below the page. There is no phone layout: the console is built for windows 1,024 px wide and up.

You provide the page's content and, if it has one, the pane's. The frame comes from `ui/index.html` and `ui/css/shell.css`; a page module only draws into it.
