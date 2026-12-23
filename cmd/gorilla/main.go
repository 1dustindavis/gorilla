package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/1dustindavis/gorilla/pkg/facts"
	"go.yaml.in/yaml/v4"

	"github.com/1dustindavis/gorilla/pkg/config"
	"github.com/1dustindavis/gorilla/pkg/managedrun"
	"github.com/1dustindavis/gorilla/pkg/service"
)

var (
	collectFactsFunc                                 = facts.Collect
	configGetFunc                                    = config.FromFlags
	managedRunFunc            managedrun.RunFunc     = managedRun
	serviceManagedRunFunc     managedrun.RunFunc     = managedRunUnlocked
	serviceManagedItemRunFunc managedrun.ItemRunFunc = managedItemRunUnlocked
	runServiceFunc                                   = func(cfg config.Configuration) error {
		return service.Run(cfg, serviceManagedRunFunc, serviceManagedItemRunFunc)
	}
	sendServiceCommandFunc = service.SendCommand
	runServiceActionFunc   = service.RunAction
	serviceStatusFunc      = service.ServiceStatus
)

func main() {
	if err := run(os.Args); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if isAdminCommand(args) {
		return runAdmin(args[2:], os.Stdout)
	}
	if err := flag.CommandLine.Parse(args[1:]); err != nil {
		return err
	}
	if flag.Arg(0) == "facts" {
		if config.RunSummaryRequested() {
			return fmt.Errorf("-run-summary cannot be used with facts")
		}
		flags := flag.NewFlagSet("gorilla facts", flag.ContinueOnError)
		path := config.ConfigPath()
		flags.StringVar(&path, "config", path, "configuration file")
		flags.StringVar(&path, "c", path, "configuration file")
		jsonOutput := flags.Bool("json", false, "print facts as JSON")
		if err := flags.Parse(flag.Args()[1:]); err != nil {
			return err
		}
		if flags.NArg() != 0 {
			return fmt.Errorf("unexpected facts argument %q", flags.Arg(0))
		}
		cfg, err := config.Read(path)
		if err != nil {
			return err
		}
		s, err := collectFactsFunc(cfg.AppDataPath)
		if err != nil {
			return err
		}
		if *jsonOutput {
			return json.NewEncoder(os.Stdout).Encode(s)
		}
		b, err := yaml.Marshal(s)
		if err != nil {
			return err
		}
		_, err = os.Stdout.Write(b)
		return err
	}
	if flag.NArg() != 0 {
		return fmt.Errorf("unexpected argument %q", flag.Arg(0))
	}
	return route(configGetFunc())
}

func route(cfg config.Configuration) error {
	if cfg.ServiceInstall {
		if err := runServiceActionFunc(cfg, "install"); err != nil {
			return err
		}
		fmt.Println("Service installed successfully")
		return nil
	}

	if cfg.ServiceRemove {
		if err := runServiceActionFunc(cfg, "remove"); err != nil {
			return err
		}
		fmt.Println("Service removed successfully")
		return nil
	}

	if cfg.ServiceStart {
		if err := runServiceActionFunc(cfg, "start"); err != nil {
			return err
		}
		fmt.Println("Service started successfully")
		return nil
	}

	if cfg.ServiceStop {
		if err := runServiceActionFunc(cfg, "stop"); err != nil {
			return err
		}
		fmt.Println("Service stopped successfully")
		return nil
	}

	if cfg.ServiceStatus {
		status, err := serviceStatusFunc(cfg)
		if err != nil {
			return err
		}
		fmt.Println("Service status:")
		fmt.Println(status)
		return nil
	}

	if cfg.ServiceCommand != "" {
		resp, err := sendServiceCommandFunc(cfg, cfg.ServiceCommand)
		if err != nil {
			return err
		}
		action := cfg.ServiceCommand
		if i := strings.Index(action, ":"); i >= 0 {
			action = action[:i]
		}
		action = strings.ToLower(strings.TrimSpace(action))

		if len(resp.Items) > 0 {
			for _, item := range resp.Items {
				fmt.Println(item)
			}
			return nil
		}
		if resp.OperationID != "" {
			fmt.Printf("operationId: %s\n", resp.OperationID)
		}
		if resp.Message != "" {
			fmt.Println(resp.Message)
			return nil
		}
		switch action {
		case "listoptionalinstalls":
			fmt.Println("none")
		case "installitem":
			fmt.Println("InstallItem accepted by service")
		case "removeitem":
			fmt.Println("RemoveItem accepted by service")
		case "streamoperationstatus":
			fmt.Println("StreamOperationStatus acknowledged by service")
		default:
			fmt.Println("Service command completed successfully")
		}
		return nil
	}

	if cfg.ServiceMode {
		return runServiceFunc(cfg)
	}

	_, err := managedRunFunc(cfg)
	return err
}
