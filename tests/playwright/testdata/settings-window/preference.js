import {post} from "./ui.js";

const form = document.querySelector("#preferences-form");
form.addEventListener("submit", async event => {
  event.preventDefault();
  await post("preference", {draft: form.elements.draft.checked});
  form.querySelector(".preference-note").textContent = "Сохранено";
});
