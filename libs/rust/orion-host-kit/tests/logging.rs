#[test]
fn init_logging_installs_a_usable_subscriber() {
    orion_host_kit::init_logging("orion-host-kit-tests");

    tracing::info!(service = "orion-host-kit-tests", answer = 42, "test event");
}
