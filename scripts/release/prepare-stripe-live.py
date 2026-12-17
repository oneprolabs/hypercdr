#!/usr/bin/env python3
"""Prepare Stripe live objects and a private HyperCDR stripe-live.env."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import stat
import sys
from urllib.error import HTTPError
from urllib.parse import urlencode, urlsplit
from urllib.request import Request, urlopen

EVENTS = (
    "checkout.session.completed checkout.session.expired "
    "customer.subscription.created customer.subscription.updated customer.subscription.deleted "
    "invoice.paid invoice.payment_failed invoice.voided charge.refunded "
    "charge.dispute.created charge.dispute.closed "
    "subscription_schedule.created subscription_schedule.updated subscription_schedule.released "
    "subscription_schedule.completed subscription_schedule.canceled subscription_schedule.aborted"
).split()
PRICE_KEYS = {
    "month": ("HCDR_STRIPE_FLEX_MONTHLY_PRICE_ID", 4900),
    "year": ("HCDR_STRIPE_FLEX_ANNUAL_PRICE_ID", 49000),
}


def private_text(path):
    with path.open() as file:
        if not stat.S_ISREG(os.fstat(file.fileno()).st_mode) or os.fstat(file.fileno()).st_mode & 0o077:
            raise ValueError(f"Use an owner-only regular file for {path}")
        return file.read()


def stripe(key, path, fields=None, idem=None):
    headers = {"Authorization": "Bearer " + key}
    if idem:
        headers["Idempotency-Key"] = idem
    request = Request("https://api.stripe.com/v1/" + path,
                      None if fields is None else urlencode(fields).encode(), headers)
    try:
        with urlopen(request, timeout=30) as response:
            return json.load(response)
    except HTTPError as error:
        raise ValueError(f"Stripe returned HTTP {error.code} for {path}") from None


def check_price(price, interval):
    recurring = price.get("recurring") or {}
    if (price.get("active") is not True or price.get("currency") != "usd"
            or price.get("unit_amount") != PRICE_KEYS[interval][1]
            or price.get("billing_scheme") != "per_unit" or price.get("transform_quantity")
            or recurring.get("interval") != interval or recurring.get("interval_count") != 1
            or recurring.get("usage_type") != "licensed"):
        raise ValueError(f"Unexpected Flex {interval} price. Expected active USD recurring per-node pricing.")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--sandbox-config", type=Path, required=True)
    parser.add_argument("--live-api-key-file", type=Path, help="Owner-only file containing the runtime rk_live_ key (required with --apply)")
    parser.add_argument("--provisioning-key-file", type=Path, help="Owner-only file containing a live key allowed to create Stripe objects")
    parser.add_argument("--webhook-url", default="https://app.hypercdr.com/api/v1/saas/subscription/webhook")
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--apply", action="store_true", help="Create live Stripe objects and write the private env file")
    args = parser.parse_args()

    url = urlsplit(args.webhook_url)
    if (url.scheme != "https" or not url.hostname or url.username or url.password
            or url.query or url.fragment or url.path != "/api/v1/saas/subscription/webhook"):
        raise ValueError("Use an HTTPS HyperCDR subscription webhook URL")
    config = dict(line.split("=", 1) for line in private_text(args.sandbox_config).splitlines()
                  if line.strip() and not line.lstrip().startswith("#"))
    test_key = config["HCDR_STRIPE_SECRET_KEY"]
    if config.get("HCDR_STRIPE_MODE") != "test" or not test_key.startswith(("rk_test_", "sk_test_")):
        raise ValueError("Expected a sandbox config in test mode")
    prices = {}
    for interval, (variable, _) in PRICE_KEYS.items():
        price_id = config[variable]
        if not price_id.startswith("price_") or not price_id.replace("_", "").isalnum():
            raise ValueError(f"Invalid sandbox Price ID in {variable}")
        price = stripe(test_key, "prices/" + price_id)
        check_price(price, interval)
        if price.get("livemode") is not False:
            raise ValueError("Expected a sandbox Stripe price")
        prices[interval] = price
    if not args.apply:
        print(f"Verified sandbox Flex prices. Planned live webhook: {args.webhook_url}")
        return

    if not args.live_api_key_file:
        parser.error("--apply requires --live-api-key-file")
    runtime_key = private_text(args.live_api_key_file).strip()
    if not runtime_key.startswith("rk_live_") or len(runtime_key.split()) != 1:
        raise ValueError("Expected a single live restricted API key")
    key = private_text(args.provisioning_key_file).strip() if args.provisioning_key_file else runtime_key
    if not key.startswith(("rk_live_", "sk_live_")) or len(key.split()) != 1:
        raise ValueError("Expected a single live provisioning key")
    if not args.output.parent.is_dir() or args.output.parent.stat().st_mode & 0o077:
        raise ValueError("Create the output parent directory with mode 0700")
    # Reserve the output before calling Stripe and refuse to overwrite a prepared configuration.
    fd = os.open(args.output, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
    identity = hashlib.sha256(args.webhook_url.encode()).hexdigest()[:20]
    product_id = "hcdr_flex_" + identity
    try:
        with os.fdopen(fd, "w") as output:
            try:
                product = stripe(key, "products/" + product_id)
            except ValueError as error:
                if str(error) != f"Stripe returned HTTP 404 for products/{product_id}":
                    raise
                product = stripe(key, "products", {"id": product_id, "name": "HyperCDR Flex",
                                 "metadata[hypercdr_deployment]": identity}, "hcdr-flex-product-" + identity)
            if product.get("metadata", {}).get("hypercdr_deployment") != identity or product.get("livemode") is not True:
                raise ValueError("The live product ID is already owned by another configuration")
            live_ids = {}
            for interval, price in prices.items():
                lookup = f"hcdr_flex_{identity}_{interval}"
                query = urlencode({"lookup_keys[]": lookup})
                found = stripe(key, "prices?" + query)["data"]
                if len(found) > 1:
                    raise ValueError(f"Multiple live prices found for {interval}")
                live = found[0] if found else stripe(key, "prices", {
                    "product": product_id, "currency": "usd", "unit_amount": price["unit_amount"],
                    "recurring[interval]": interval, "lookup_key": lookup,
                }, "hcdr-flex-price-" + lookup)
                check_price(live, interval)
                if live.get("product") != product_id or live.get("livemode") is not True:
                    raise ValueError("Live price does not match the deployment product")
                check_price(stripe(runtime_key, "prices/" + live["id"]), interval)
                live_ids[interval] = live["id"]

            endpoint_query = "webhook_endpoints?limit=100"
            while True:
                endpoints = stripe(key, endpoint_query)
                if any(endpoint["url"] == args.webhook_url for endpoint in endpoints["data"]):
                    raise ValueError("A live webhook already exists at this URL. Use its signing secret from Stripe Dashboard.")
                if not endpoints["has_more"]:
                    break
                endpoint_query = "webhook_endpoints?" + urlencode(
                    {"limit": 100, "starting_after": endpoints["data"][-1]["id"]})
            endpoint = stripe(key, "webhook_endpoints",
                              [("url", args.webhook_url), ("api_version", "2026-11-18.endive")] + [("enabled_events[]", event) for event in EVENTS],
                              "hcdr-flex-webhook-" + identity)
            output.write(
                f"HCDR_STRIPE_MODE=live\nHCDR_STRIPE_SECRET_KEY={runtime_key}\n"
                f"HCDR_STRIPE_WEBHOOK_SECRET={endpoint['secret']}\n"
                + "".join(f"{variable}={live_ids[interval]}\n"
                          for interval, (variable, _) in PRICE_KEYS.items())
            )
            output.flush()
            os.fsync(output.fileno())
    except Exception:
        if args.output.stat().st_size == 0:
            args.output.unlink()
        raise
    print(f"Prepared {args.output} (0600). Product: {product_id}. Webhook: {endpoint['id']}.")


if __name__ == "__main__":
    try:
        main()
    except (ValueError, OSError, KeyError) as error:
        sys.exit(str(error))
